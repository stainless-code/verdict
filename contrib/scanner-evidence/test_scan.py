"""Offline adapter contract, invoked by the scanner-evidence shell eval.

It speaks the extension protocol to the program directly, with a stub engine.
Verdict's own tests run the same program inside the sandbox.
"""
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

PROGRAM = Path(__file__).with_name('verdict-evidence-opengrep')

# The stub accepts exactly the arguments the real engine was checked with, as
# that engine rejects an option it does not know. Then it prints a report.
STUB = '''#!/bin/sh
if [ "$1" = --version ]; then echo 2.0.0; exit; fi
[ "$*" = "scan --config $3 --json --disable-nosem --timeout 10 --max-memory 1024 --jobs 1 ." ] || exit 9
grep -q 'id: verdict.go.insecure-tls' "$3" || exit 9
cat <<'EOF'
{"paths":{"scanned":["a.go"]},"errors":[],"results":[
{"check_id":"tmp.verdict.x.verdict.go.insecure-tls","path":"./a.go","start":{"line":3},"end":{"line":4},"extra":{"message":"password=hunter2","lines":"SECRET","dataflow_trace":"token=secret"}}]}
EOF
'''

FOUND = {'rule_id': 'verdict.go.insecure-tls', 'path': 'a.go', 'start_line': 3, 'line': 4,
         'severity': 'informational', 'message': 'TLS certificate verification is disabled.'}


class Contract(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.stub = self.root / 'opengrep'

    def invoke(self, stub=STUB, versions=('1',), method='scan', changed=('a.go',), tools=True,
               seconds=300, request=True):
        self.stub.write_text(stub, encoding='utf-8')
        self.stub.chmod(0o700)
        lines = [{'type': 'hello', 'kind': 'evidence', 'name': 'opengrep', 'protocol_versions': list(versions),
                  'limits': {'timeout_seconds': seconds}}]
        if request:
            lines.append({'type': 'request', 'method': method, 'params': {
                'view': str(self.root), 'tools': {'opengrep': str(self.stub)} if tools else {},
                'changed': [{'path': path, 'ranges': [[1, 1]]} for path in changed]}})
        done = subprocess.run([sys.executable, '-I', str(PROGRAM)], check=True, capture_output=True,
                              input=''.join(json.dumps(line) + '\n' for line in lines).encode())
        for secret in (b'hunter2', b'SECRET', b'token=secret'):
            self.assertNotIn(secret, done.stdout + done.stderr)
        return [json.loads(line) for line in done.stdout.splitlines()]

    def result(self, **kwargs):
        hello, result = self.invoke(**kwargs)
        self.assertEqual(hello, {'type': 'hello', 'protocol_version': '1', 'kind': 'evidence', 'name': 'opengrep',
                                 'version': 'opengrep 2.0.0', 'methods': ['scan']})
        return result

    def test_complete(self):
        self.assertEqual(self.result(), {'type': 'result', 'status': 'complete', 'candidates': [FOUND]})

    def test_any_doubt_is_incomplete(self):
        cases = [
            ('a changed file was not scanned', {'changed': ('a.go', 'notes.md')}, 1),
            ('scanned no file', {'stub': STUB.replace('"scanned":["a.go"]', '"scanned":[]')}, 1),
            ('reported errors', {'stub': STUB.replace('"errors":[]', '"errors":[{"type":"x"}]')}, 1),
            ('outside the shipped rules', {'stub': STUB.replace('verdict.go.insecure-tls","path', 'other.rule","path')}, 0),
            ('outside the shipped rules or the view', {'stub': STUB.replace('"./a.go"', '"../a.go"')}, 0),
            ('could not be read', {'stub': STUB.replace('"errors":[],', '')}, 1),
            ('could not be read', {'stub': '#!/bin/sh\necho 2.0.0\n'}, 0),
            ('exited 7', {'stub': '#!/bin/sh\nexit 7\n'}, 0),
            ('not Opengrep 2.0.0', {'stub': '#!/bin/sh\necho 1.0.0\n'}, 0),
            ('ran out of time', {'stub': '#!/bin/sh\nexec sleep 20\n', 'seconds': 11}, 0),
            ('could not be started', {'stub': '#!/nowhere\n'}, 0),
            ('pins no "opengrep" tool', {'tools': False}, 0),
        ]
        for reason, kwargs, found in cases:
            with self.subTest(reason):
                result = self.result(**kwargs)
                self.assertEqual(result['status'], 'incomplete')
                self.assertIn(reason, result['reason'])
                self.assertEqual(len(result['candidates']), found)

    def test_one_deadline_for_both_runs(self):
        # Three seconds in all: the version probe takes two, so a scan that
        # takes two more must be cut off while there is still time to report.
        slow = STUB.replace('echo 2.0.0; exit;', 'sleep 2; echo 2.0.0; exit;').replace('cat <<', 'sleep 2\ncat <<')
        result = self.result(stub=slow, seconds=13)
        self.assertEqual((result['status'], result.get('reason')), ('incomplete', 'the engine ran out of time'))

    def test_too_many_matches(self):
        match = '{"check_id":"verdict.ts.eval","path":"a.go","start":{"line":1},"end":{"line":1}}'
        report = '{"paths":{"scanned":["a.go"]},"errors":[],"results":[%s]}' % ','.join([match] * 101)
        (self.root / 'report').write_text(report, encoding='utf-8')
        result = self.result(stub='#!/bin/sh\nif [ "$1" = --version ]; then echo 2.0.0; exit; fi\ncat report\n')
        self.assertEqual(result['status'], 'incomplete')
        self.assertEqual(len(result['candidates']), 100)

    def test_refusals(self):
        self.assertEqual([m.get('code') for m in self.invoke(versions=('2',))], ['unsupported-protocol'])
        self.assertEqual([m.get('code') for m in self.invoke(request=False)], ['no-request'])
        self.assertEqual([m['type'] for m in self.invoke(method='other')], ['hello', 'error'])


if __name__ == '__main__':
    unittest.main()
