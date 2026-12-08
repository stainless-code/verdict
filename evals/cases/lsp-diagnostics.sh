#!/usr/bin/env bash
#
# `verdict lsp` end to end over stdio: Content-Length framing, the advertised
# capability set, publishDiagnostics on initialized and didOpen with the
# exact severity, code, and range, no frame for an unchanged save or any
# didChange (proved by frame order against a barrier request), a refresh
# that clears a finding triaged out of band, the exit contract, a store no
# read ever writes, roots that must sit in a git checkout, client workspace
# folders without --root, nested roots merged per file, hover and code
# actions on a finding, an accept that `show` then reads, and --read-only.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"
# shellcheck source=../lib/lsp.sh
. "$HERE/../lib/lsp.sh"

RAW="$EVAL_SANDBOX/lsp-out.bin"
ERR="$EVAL_SANDBOX/lsp-err.txt"
OUT="$EVAL_SANDBOX/lsp-out.jsonl"
SIG_CRIT="c111111111111111111111111111111111111111"
SIG_INFO="d333333333333333333333333333333333333333"
SIG_FP="e444444444444444444444444444444444444444"

finding() { # sig status severity line
  jq -cn --arg s "$1" --arg st "$2" --arg sev "$3" --argjson l "$4" '{
    kind: "inline", path: "notes.txt", side: "RIGHT", line: $l, anchored: true,
    body: ("Finding " + $s[0:8] + " body with enough substance."), suggestion: null,
    inBounds: true, rigor: "walked", severity: $sev, sig: $s, sig_version: "1",
    firstSeen: "aaaaaaa", lastSeen: "aaaaaaa", status: $st, rationale: "", history: []}'
}

# run_lsp runs the server in this shell (never as a pipeline stage, which
# would lose EVAL_STATUS to a subshell); stdin carries the frames.
run_lsp() { # stdin = frames; args = lsp flags
  set +e
  (cd "$EVAL_SANDBOX" && "$EVAL_CLI" lsp "$@" >"$RAW" 2>"$ERR")
  EVAL_STATUS=$?
  set -e
}

# split_frames turns the raw stdout into one JSON body per line.
split_frames() {
  if lsp_bodies "$RAW" >"$OUT"; then :; else bad "stdout is not pure LSP frames"; fi
}

# The served root must be inside a git checkout.
git -C "$EVAL_SANDBOX" init -q
eval_mk_bundle local-lsp
printf '[%s,%s,%s]' "$(finding "$SIG_CRIT" open critical 2)" "$(finding "$SIG_INFO" open informational 1)" \
  "$(finding "$SIG_FP" false-positive important 3)" | eval_write_findings local-lsp
STORE="$EVAL_SANDBOX/.verdict/state/local-lsp/findings.json"
store_sum() { { sha256sum "$STORE" 2>/dev/null || shasum -a 256 "$STORE"; } | cut -d' ' -f1; }
BEFORE="$(store_sum)"
# TMPDIR may end in a slash; the server spells URIs from the cleaned root,
# so the client here does too (a different spelling is cleared and replaced,
# which the unit tests pin).
SANDBOX="$(printf '%s' "$EVAL_SANDBOX" | tr -s '/')"
URI="$(lsp_file_uri "$SANDBOX/notes.txt")"
TEXT="$(printf 'top\nnew line\nbottom\n')"
open_msg="$(jq -cn --arg u "$URI" --arg t "$TEXT"$'\n' '{jsonrpc:"2.0",method:"textDocument/didOpen",
  params:{textDocument:{uri:$u,languageId:"plaintext",version:1,text:$t}}}')"
save_msg="$(jq -cn --arg u "$URI" --arg t "$TEXT"$'\n' '{jsonrpc:"2.0",method:"textDocument/didSave",
  params:{textDocument:{uri:$u},text:$t}}')"
change_msg() { jq -cn --arg u "$URI" --argjson v "$1" '{jsonrpc:"2.0",method:"textDocument/didChange",
  params:{textDocument:{uri:$u,version:$v},contentChanges:[{text:"edited\n"}]}}'; }

# An editor with code action literal support, the shape most legs assert.
EDITOR_CAPS='{"textDocument":{"codeAction":{"codeActionLiteralSupport":{"codeActionKind":{"valueSet":["quickfix"]}}}}}'

# Leg 1: handshake, initial publish, didOpen, then an unchanged save and two
# keystrokes that must write nothing before the barrier's -32601.
{
  lsp_frame '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"processId":null,"capabilities":'"$EDITOR_CAPS"'}}'
  lsp_frame '{"jsonrpc":"2.0","method":"initialized","params":{}}'
  lsp_frame "$open_msg"
  lsp_frame '{"jsonrpc":"2.0","id":2,"method":"verdict/barrier"}'
  lsp_frame "$save_msg"
  lsp_frame "$(change_msg 2)"
  lsp_frame "$(change_msg 3)"
  lsp_frame '{"jsonrpc":"2.0","id":3,"method":"verdict/barrier"}'
  lsp_frame '{"jsonrpc":"2.0","id":4,"method":"shutdown"}'
  lsp_frame '{"jsonrpc":"2.0","method":"exit"}'
} >"$EVAL_SANDBOX/leg1.frames"
run_lsp --root "$EVAL_SANDBOX" --no-watch <"$EVAL_SANDBOX/leg1.frames"
split_frames
if [ "$EVAL_STATUS" -eq 0 ]; then good "shutdown then exit exits 0"; else bad "exit $EVAL_STATUS (want 0): $(head -c 300 "$ERR")"; fi
if jq -se 'length > 0 and all(.[]; .jsonrpc == "2.0")' <"$OUT" >/dev/null; then
  good "stdout is JSON-RPC 2.0 frames only"
else
  bad "a stdout frame is not JSON-RPC 2.0"
fi
if jq -se '.[] | select(.id == 1) | .result |
  (.serverInfo.name == "verdict") and (.capabilities.positionEncoding == "utf-16") and
  (.capabilities.textDocumentSync == {openClose: true, change: 1, save: {includeText: true}}) and
  (.capabilities.hoverProvider == true) and (.capabilities.codeActionProvider == {codeActionKinds: ["quickfix"]}) and
  (.capabilities.executeCommandProvider.commands == ["verdict.refresh", "verdict.bundles", "verdict.findings", "verdict.threads",
    "verdict.patch", "verdict.packTest", "verdict.accept", "verdict.dismiss", "verdict.verify", "verdict.promote"]) and
  (.capabilities | keys == ["codeActionProvider", "executeCommandProvider", "hoverProvider", "positionEncoding", "textDocumentSync"])' <"$OUT" >/dev/null; then
  good "initialize advertises full sync, save text, hover, quickfix code actions, and the ten commands (no applyPatch without workspace/applyEdit and documentChanges)"
else
  bad "initialize capabilities drifted: $(jq -sc '.[] | select(.id == 1)' <"$OUT")"
fi
if jq -se --arg u "$URI" --arg c "$SIG_CRIT" --arg i "$SIG_INFO" '
  [.[] | select(.method == "textDocument/publishDiagnostics")] |
  (length == 2) and (.[0].params.version == null) and (.[1].params.uri == $u) and (.[1].params.version == 1) and
  ([.[].params.diagnostics | map(.code)] == [[$i, $c], [$i, $c]]) and
  (.[1].params.diagnostics[1] | (.severity == 1) and (.source == "verdict") and
    (.range == {start: {line: 1, character: 0}, end: {line: 1, character: 8}}) and
    (.message == "Finding c1111111 body with enough substance. · rigor walked") and
    (.data.anchor == "exact") and (.data.span_matches == true) and (.data.bundle == "local-lsp")) and
  (.[1].params.diagnostics[0] | (.severity == 3) and (.range.start.line == 0))' <"$OUT" >/dev/null; then
  good "initialized and didOpen publish critical→1 and informational→3 at exact ranges; false-positive never publishes"
else
  bad "publishDiagnostics frames drifted: $(jq -sc '[.[] | select(.method)]' <"$OUT")"
fi
if jq -se '[.[] | (.id // .method)] as $seq | ($seq | index(3)) == (($seq | index(2)) + 1)' <"$OUT" >/dev/null; then
  good "an unchanged save and two didChange notifications wrote zero frames (barrier 3 follows barrier 2)"
else
  bad "frames appeared between the barriers: $(jq -sc '[.[] | (.id // .method)]' <"$OUT")"
fi

# Leg 2: a triage in a terminal mid-session, then verdict.refresh clears it.
# The producer runs beside the server, so the rewrite lands mid-stream; the
# assertion reads only the final published set, which holds whichever frame
# the server read first.
leg2() {
  lsp_frame '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{}}}'
  lsp_frame '{"jsonrpc":"2.0","method":"initialized","params":{}}'
  lsp_frame "$open_msg"
  printf '[%s,%s]' "$(finding "$SIG_CRIT" wont-fix critical 2)" "$(finding "$SIG_INFO" open informational 1)" |
    eval_write_findings local-lsp
  lsp_frame '{"jsonrpc":"2.0","id":2,"method":"workspace/executeCommand","params":{"command":"verdict.refresh"}}'
  lsp_frame '{"jsonrpc":"2.0","id":3,"method":"workspace/executeCommand","params":{"command":"verdict.reviewFile"}}'
  lsp_frame '{"jsonrpc":"2.0","id":4,"method":"shutdown"}'
  lsp_frame '{"jsonrpc":"2.0","method":"exit"}'
}
run_lsp --root "$EVAL_SANDBOX" --no-watch < <(leg2)
split_frames
if jq -se --arg u "$URI" --arg i "$SIG_INFO" '
  ([.[] | select(.method == "textDocument/publishDiagnostics" and .params.uri == $u)] | last.params.diagnostics | map(.code)) == [$i] and
  (.[] | select(.id == 2) | .result.roots[0].bundle == "local-lsp")' <"$OUT" >/dev/null; then
  good "verdict.refresh republishes and the wont-fix finding is cleared"
else
  bad "refresh did not clear the triaged finding: $(jq -sc '[.[] | select(.id == 2 or .method)]' <"$OUT")"
fi
if jq -se '.[] | select(.id == 3) | .error | (.code == -32602) and (.data.code == "bad-params") and (.data.hint | startswith("try: "))' <"$OUT" >/dev/null; then
  good "an unadvertised command refuses -32602 bad-params with a hint"
else
  bad "unknown command answer drifted: $(jq -sc '.[] | select(.id == 3)' <"$OUT")"
fi
AFTER="$(store_sum)"
EXPECT="$(printf '[%s,%s]' "$(finding "$SIG_CRIT" wont-fix critical 2)" "$(finding "$SIG_INFO" open informational 1)" |
  { sha256sum 2>/dev/null || shasum -a 256; } | cut -d' ' -f1)"
if [ "$AFTER" = "$EXPECT" ] && [ "$BEFORE" != "$AFTER" ]; then
  good "the findings store holds exactly what the terminal wrote: reading and refreshing wrote nothing"
else
  bad "findings.json changed under the server"
fi

# Leg 3: the exit contract and the start refusals.
{
  lsp_frame '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{}}}'
  lsp_frame '{"jsonrpc":"2.0","method":"exit"}'
} >"$EVAL_SANDBOX/leg3.frames"
run_lsp --root "$EVAL_SANDBOX" --no-watch <"$EVAL_SANDBOX/leg3.frames"
split_frames
if [ "$EVAL_STATUS" -eq 1 ] && jq -se 'length == 1 and .[0].id == 1' <"$OUT" >/dev/null; then
  good "exit without shutdown exits 1 after answering initialize"
else
  bad "exit without shutdown = $EVAL_STATUS (want 1)"
fi
run_lsp --root "$EVAL_SANDBOX" --bundle local-nope --json </dev/null
if [ "$EVAL_STATUS" -eq 1 ] && jq -e '.error.code == "missing-bundle"' <"$RAW" >/dev/null; then
  good "--bundle naming no bundle refuses missing-bundle before serving"
else
  bad "--bundle local-nope = exit $EVAL_STATUS: $(head -c 300 "$RAW")"
fi
# A directory outside any checkout (the sandbox itself is one now).
BARE="$(eval_fixture_scratch)/not-a-checkout"
mkdir -p "$BARE"
run_lsp --root "$BARE" --json </dev/null
if [ "$EVAL_STATUS" -eq 1 ] && jq -e '.error.code == "not-a-repo"' <"$RAW" >/dev/null; then
  good "a --root outside any git checkout refuses not-a-repo"
else
  bad "--root <non-checkout> = exit $EVAL_STATUS: $(head -c 300 "$RAW")"
fi

# Leg 4: no --root. The client's rootUri is the served root, the workspace
# folder capability is advertised, and a folder outside a checkout is
# dropped with a warning (served from a directory that is not one).
ROOT_URI="$(lsp_file_uri "$SANDBOX")"
BARE_URI="$(lsp_file_uri "$BARE")"
{
  lsp_frame "$(jq -cn --arg r "$ROOT_URI" --arg b "$BARE_URI" '{jsonrpc:"2.0",id:1,method:"initialize",
    params:{capabilities:{},workspaceFolders:[{uri:$r,name:"w"},{uri:$b,name:"bare"}]}}')"
  lsp_frame '{"jsonrpc":"2.0","method":"initialized","params":{}}'
  lsp_frame '{"jsonrpc":"2.0","id":2,"method":"shutdown"}'
  lsp_frame '{"jsonrpc":"2.0","method":"exit"}'
} >"$EVAL_SANDBOX/leg4.frames"
set +e
(cd "$BARE" && "$EVAL_CLI" lsp --no-watch >"$RAW" 2>"$ERR") <"$EVAL_SANDBOX/leg4.frames"
EVAL_STATUS=$?
set -e
split_frames
if [ "$EVAL_STATUS" -eq 0 ] && jq -se --arg u "$URI" '
  (.[] | select(.id == 1) | .result.capabilities.workspace.workspaceFolders == {supported: true, changeNotifications: true}) and
  ([.[] | select(.method == "window/logMessage") | .params.message | select(contains("not inside a git checkout"))] | length == 1) and
  ([.[] | select(.method == "textDocument/publishDiagnostics") | .params.uri] | index($u) != null)' <"$OUT" >/dev/null; then
  good "without --root the client's workspace folders are served and a non-checkout folder is dropped"
else
  bad "workspace mode drifted (exit $EVAL_STATUS): $(jq -sc '[.[] | select(.id == 1 or .method)]' <"$OUT" | head -c 600)"
fi

# Leg 5: nested roots. A file both roots reach gets one merged set.
mkdir -p "$EVAL_SANDBOX/inner/.verdict/state/local-in"
printf '[%s]' "$(finding "$SIG_CRIT" open critical 1 | jq -c '.path = "inner/x.go"')" | eval_write_findings local-lsp
printf '[%s]' "$(finding "$SIG_INFO" open informational 2 | jq -c '.path = "x.go"')" \
  >"$EVAL_SANDBOX/inner/.verdict/state/local-in/findings.json"
{
  lsp_frame '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{}}}'
  lsp_frame '{"jsonrpc":"2.0","method":"initialized","params":{}}'
  lsp_frame '{"jsonrpc":"2.0","id":2,"method":"workspace/executeCommand","params":{"command":"verdict.refresh"}}'
  lsp_frame '{"jsonrpc":"2.0","id":3,"method":"shutdown"}'
  lsp_frame '{"jsonrpc":"2.0","method":"exit"}'
} >"$EVAL_SANDBOX/leg5.frames"
run_lsp --root "$EVAL_SANDBOX" --root "$EVAL_SANDBOX/inner" --no-watch <"$EVAL_SANDBOX/leg5.frames"
split_frames
INNER_URI="$(lsp_file_uri "$SANDBOX/inner/x.go")"
if [ "$EVAL_STATUS" -eq 0 ] && jq -se --arg u "$INNER_URI" --arg c "$SIG_CRIT" --arg i "$SIG_INFO" '
  [.[] | select(.method == "textDocument/publishDiagnostics" and .params.uri == $u)] as $p |
  ($p | length == 1) and ($p[0].params.diagnostics | map(.code) == [$c, $i]) and
  ($p[0].params.diagnostics | map(.data.root) | unique | length == 2) and
  (.[] | select(.id == 2) | .result.published == 0)' <"$OUT" >/dev/null; then
  good "nested roots merge one file into one publish carrying both roots, and a refresh sends nothing new"
else
  bad "nested roots drifted: $(jq -sc '[.[] | select(.method == "textDocument/publishDiagnostics" or .id == 2)]' <"$OUT" | head -c 900)"
fi

# Leg 6: hover and code actions on a finding, then the accept action's own
# command in a second session, which `show` reads back; --read-only offers no
# action and refuses the same command.
printf '[%s]' "$(finding "$SIG_CRIT" open critical 2)" | eval_write_findings local-lsp
at_line() { jq -cn --arg u "$URI" --argjson id "$1" --arg m "$2" '{jsonrpc:"2.0",id:$id,method:$m,
  params:{textDocument:{uri:$u},position:{line:1,character:0},
    range:{start:{line:1,character:0},end:{line:1,character:0}},context:{diagnostics:[]}}}'; }
CAPS="$EDITOR_CAPS"
session() { # stdout = a whole session running the given request bodies
  lsp_frame '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":'"$CAPS"'}}'
  lsp_frame '{"jsonrpc":"2.0","method":"initialized","params":{}}'
  local body
  for body in "$@"; do lsp_frame "$body"; done
  lsp_frame '{"jsonrpc":"2.0","id":9,"method":"shutdown"}'
  lsp_frame '{"jsonrpc":"2.0","method":"exit"}'
}
session "$(at_line 2 textDocument/hover)" "$(at_line 3 textDocument/codeAction)" >"$EVAL_SANDBOX/leg6.frames"
run_lsp --root "$EVAL_SANDBOX" --no-watch <"$EVAL_SANDBOX/leg6.frames"
split_frames
if jq -se '.[] | select(.id == 2) | .result.contents | (.kind == "markdown") and
  (.value | startswith("**critical** · rigor `walked` · `open`")) and
  (.value | contains("- Proof: no check for this finding"))' <"$OUT" >/dev/null; then
  good "hover shows the finding's severity, rung, status, and proof"
else
  bad "hover drifted: $(jq -sc '.[] | select(.id == 2)' <"$OUT" | head -c 600)"
fi
if jq -se '.[] | select(.id == 3) | .result |
  map(.command.command) == ["verdict.accept", "verdict.dismiss", "verdict.dismiss", "verdict.dismiss"]' <"$OUT" >/dev/null; then
  good "code actions offer accept and three dismissals, and no verify without a check"
else
  bad "code actions drifted: $(jq -sc '.[] | select(.id == 3)' <"$OUT" | head -c 600)"
fi
CAPS='{"textDocument":{"hover":{"contentFormat":["plaintext"]}}}'
session "$(at_line 2 textDocument/hover)" "$(at_line 3 textDocument/codeAction)" >"$EVAL_SANDBOX/leg6plain.frames"
CAPS="$EDITOR_CAPS"
cp "$OUT" "$EVAL_SANDBOX/leg6.out"
run_lsp --root "$EVAL_SANDBOX" --no-watch <"$EVAL_SANDBOX/leg6plain.frames"
split_frames
if jq -se '(.[] | select(.id == 1) | .result.capabilities.codeActionProvider == true) and
  (.[] | select(.id == 2) | .result.contents | (.kind == "plaintext") and
    (.value | startswith("critical · rigor walked · open"))) and
  (.[] | select(.id == 3) | .result | map(.command) ==
    ["verdict.accept", "verdict.dismiss", "verdict.dismiss", "verdict.dismiss"])' <"$OUT" >/dev/null; then
  good "a command-only, plaintext client gets commands and a plain text hover"
else
  bad "command-only client drifted: $(jq -sc '.[] | select(.id == 2 or .id == 3)' <"$OUT" | head -c 600)"
fi
cp "$EVAL_SANDBOX/leg6.out" "$OUT"
ACCEPT="$(jq -sc '.[] | select(.id == 3) | .result[0].command |
  {jsonrpc: "2.0", id: 2, method: "workspace/executeCommand", params: {command: .command, arguments: .arguments}}' <"$OUT")"
BEFORE="$(store_sum)"
session "$ACCEPT" >"$EVAL_SANDBOX/leg6ro.frames"
run_lsp --root "$EVAL_SANDBOX" --no-watch --read-only <"$EVAL_SANDBOX/leg6ro.frames"
split_frames
if [ "$(store_sum)" = "$BEFORE" ] && jq -se '(.[] | select(.id == 1) | .result.capabilities |
    (has("codeActionProvider") | not) and (.executeCommandProvider.commands == ["verdict.refresh", "verdict.bundles", "verdict.findings", "verdict.threads",
      "verdict.patch", "verdict.packTest"])) and
  (.[] | select(.id == 2) | .error.data.code == "read-only-tool")' <"$OUT" >/dev/null; then
  good "--read-only advertises no write and refuses the accept command, writing nothing"
else
  bad "--read-only drifted: $(jq -sc '.[] | select(.id == 1 or .id == 2)' <"$OUT" | head -c 600)"
fi
run_lsp --root "$EVAL_SANDBOX" --no-watch <"$EVAL_SANDBOX/leg6ro.frames"
split_frames
SHOWN="$( (cd "$EVAL_SANDBOX" && "$EVAL_CLI" show acme/app local-lsp --sig "$SIG_CRIT" --json) )"
if jq -se '.[] | select(.id == 2) | .result | (.verb == "lsp") and (.data.status == "addressed")' <"$OUT" >/dev/null &&
  jq -e '.data.item.status == "addressed"' <<<"$SHOWN" >/dev/null; then
  good "the accept command marks the finding addressed and show reads it back"
else
  bad "accept drifted: $(jq -sc '.[] | select(.id == 2)' <"$OUT" | head -c 400) $(head -c 300 <<<"$SHOWN")"
fi

set +e
"$EVAL_CLI" lsp --allow-run </dev/null >/dev/null 2>"$ERR"
EVAL_STATUS=$?
set -e
if [ "$EVAL_STATUS" -eq 2 ] && matches -F "unknown flag '--allow-run' for lsp" <"$ERR"; then
  good "--allow-run is not accepted by this build (exit 2)"
else
  bad "--allow-run = exit $EVAL_STATUS: $(head -c 200 "$ERR")"
fi

eval_end
