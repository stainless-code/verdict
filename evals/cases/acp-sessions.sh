#!/usr/bin/env bash
#
# `verdict acp` end to end over stdio, the way an ACP chat client drives it:
# the initialize gate, the agentCapabilities key, session/new with its reply
# before its available_commands_update, the four slash commands streamed as
# agent_message_chunk text that always precedes the end_turn reply, a withheld
# finding whose unique body never reaches the wire, the -32002 unknown-session
# answer, a cwd outside the root, and the exit on stdin close. Hermetic: no
# network, no model, no host API; the server only reads the fixture bundle.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

OUT="$EVAL_SANDBOX/acp-out.jsonl"
ERR="$EVAL_SANDBOX/acp-err.txt"
IN="$EVAL_SANDBOX/acp-in.fifo"
SIG_VIS="c111111111111111111111111111111111111111"
SIG_HID="f666666666666666666666666666666666666666"
CANARY="Canary-withheld-9c1e"
PR=7301
SERVER_PID=""

cleanup() {
  exec 3>&- 2>/dev/null || true
  if [ -n "$SERVER_PID" ] && kill -0 "$SERVER_PID" 2>/dev/null; then kill "$SERVER_PID" 2>/dev/null || true; fi
}
trap cleanup EXIT

# The fixture: one visible finding and one the policy withheld. The withheld
# one carries text no visible finding shares, so seeing it anywhere is a leak.
eval_mk_bundle "$PR"
jq -cn --arg s "$SIG_VIS" --arg w "$SIG_HID" --arg canary "$CANARY" '[
  {kind: "inline", path: "notes.txt", side: "RIGHT", line: 2, anchored: true,
   body: "Visible finding body with enough substance.", suggestion: null,
   inBounds: true, rigor: "walked", severity: "critical", sig: $s, sig_version: "1",
   firstSeen: "aaaaaaa", lastSeen: "aaaaaaa", status: "open", rationale: "", history: []},
  {kind: "inline", path: "notes.txt", side: "RIGHT", line: 2,
   body: ($canary + ": the staging key was committed in this hunk."), suggestion: null,
   severity: "critical", sig: $w, status: "open", rationale: "", history: [],
   withheld: {source: "agent", reason: "operator suppressed", at: "2026-11-02T12:00:00Z"},
   brief: {sites: [{path: "notes.txt", line: 2}],
           outcome: ($canary + " outcome: rotate the staging key."),
           approach: ($canary + " approach: purge it from history."),
           questions: [($canary + " question: who holds the key?")]}}
]' | eval_write_findings "$PR"

# The session id is minted by the server, so a static frame file cannot carry
# it: drive the process through a FIFO and read each reply before sending on.
mkfifo "$IN"
(cd "$EVAL_SANDBOX" && "$EVAL_CLI" acp --root "$EVAL_SANDBOX" <"$IN" >"$OUT" 2>"$ERR") &
SERVER_PID=$!
exec 3>"$IN"

send() { printf '%s\n' "$1" >&3; }

# await_reply polls until the response to request id $1 is on stdout.
await_reply() {
  for _ in $(seq 1 400); do
    if jq -se --argjson id "$1" 'any(.[]; .id == $id and (has("method") | not))' <"$OUT" >/dev/null 2>&1; then
      return 0
    fi
    sleep 0.05
  done
  bad "no response to request $1 within 20s"
  return 1
}

# chunk_text prints the agent_message_chunk text written after reply $2 (none
# for "null") and before reply $1: the answer to the prompt whose id is $1.
chunk_text() {
  jq -rs --argjson id "$1" --argjson prev "$2" '
    def at($i): to_entries | map(select(.value.id == $i and (.value | has("method") | not))) | .[0].key;
    . as $all
    | ($all | at($id)) as $end
    | (if $prev == null then -1 else ($all | at($prev)) end) as $start
    | [$all | to_entries[] | select(.key > $start and .key < $end) | .value
       | select(.method == "session/update" and .params.update.sessionUpdate == "agent_message_chunk")
       | .params.update.content.text] | join("")' <"$OUT"
}

prompt() { # id sessionId text
  jq -cn --argjson id "$1" --arg sid "$2" --arg text "$3" \
    '{jsonrpc: "2.0", id: $id, method: "session/prompt", params: {sessionId: $sid, prompt: [{type: "text", text: $text}]}}'
}

SANDBOX="$(printf '%s' "$EVAL_SANDBOX" | tr -s '/')"

# Before initialize: a request is -32600, a notification is dropped.
send "$(jq -cn --arg cwd "$SANDBOX" '{jsonrpc: "2.0", id: 1, method: "session/new", params: {cwd: $cwd, mcpServers: []}}')"
await_reply 1
if jq -se 'any(.[]; .id == 1 and .error.code == -32600)' <"$OUT" >/dev/null; then
  good "a request before initialize is refused -32600"
else
  bad "session/new before initialize was not -32600"
fi

send '{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":1,"clientCapabilities":{}}}'
await_reply 2
if jq -se 'any(.[]; .id == 2 and (.result | (.protocolVersion == 1) and (.agentCapabilities.loadSession == false)
    and (.agentCapabilities.promptCapabilities | (.image == false) and (.audio == false) and (.embeddedContext == false))
    and (.authMethods == []) and (has("capabilities") | not) and (.agentInfo.name == "verdict")))' <"$OUT" >/dev/null; then
  good "initialize answers protocol 1 with agentCapabilities, text-only prompts, and no auth methods"
else
  bad "initialize result drifted: $(cat "$OUT")"
fi

send "$(jq -cn --arg cwd "/" '{jsonrpc: "2.0", id: 3, method: "session/new", params: {cwd: $cwd, mcpServers: []}}')"
await_reply 3
if jq -se 'any(.[]; .id == 3 and .error.code == -32602 and .error.data.code == "bad-cwd")' <"$OUT" >/dev/null; then
  good "a cwd outside the served root is refused bad-cwd"
else
  bad "session/new with an outside cwd was not refused bad-cwd"
fi

send "$(jq -cn --arg cwd "$SANDBOX" '{jsonrpc: "2.0", id: 4, method: "session/new", params: {cwd: $cwd, mcpServers: []}}')"
await_reply 4
SID="$(jq -rs 'map(select(.id == 4))[0].result.sessionId // empty' <"$OUT")"
if [ -n "$SID" ] && [ "${SID#sess_}" != "$SID" ]; then
  good "session/new returns a sess_ id"
else
  bad "session/new returned no sessionId"
fi
# The reply must precede the update, or a client that learns the id from the
# reply would drop it.
for _ in $(seq 1 100); do
  jq -se --arg sid "$SID" 'any(.[]; .method == "session/update" and .params.sessionId == $sid)' <"$OUT" >/dev/null 2>&1 && break
  sleep 0.05
done
if jq -se --arg sid "$SID" '
    (to_entries | map(select(.value.id == 4))[0].key) as $reply
    | (to_entries | map(select(.value.method == "session/update" and .value.params.update.sessionUpdate == "available_commands_update"))[0]) as $note
    | ($reply < $note.key)
      and ($note.value.params.sessionId == $sid)
      and ([$note.value.params.update.availableCommands[].name] == ["bundles","findings","finding","copy"])' <"$OUT" >/dev/null; then
  good "the reply precedes available_commands_update, which names the four commands"
else
  bad "session/new ordering or the command list drifted"
fi

send "$(prompt 10 "$SID" "/bundles")"
await_reply 10
send "$(prompt 11 "$SID" "/findings $PR")"
await_reply 11
send "$(prompt 12 "$SID" "/finding $PR $SIG_HID")"
await_reply 12
send "$(prompt 13 "$SID" "/copy $PR $SIG_VIS")"
await_reply 13
send "$(prompt 14 "$SID" "what should I fix first?")"
await_reply 14

for id in 10 11 12 13 14; do
  if jq -se --argjson id "$id" 'any(.[]; .id == $id and .result.stopReason == "end_turn")' <"$OUT" >/dev/null; then
    good "prompt $id ends with stopReason end_turn"
  else
    bad "prompt $id did not end with end_turn"
  fi
done

# Each answer is the chunks between the previous reply and its own, so a reply
# written before its chunks would leave its segment empty.
if chunk_text 10 4 | matches "\`$PR\`"; then good "/bundles streams the bundle before its reply"; else bad "/bundles chunks are missing or follow the reply"; fi
if chunk_text 11 10 | matches "Visible finding body"; then good "/findings streams the visible finding before its reply"; else bad "/findings chunks are missing or follow the reply"; fi
if chunk_text 11 10 | matches "$CANARY"; then bad "/findings listed the withheld finding"; else good "/findings never lists the withheld finding"; fi
if chunk_text 12 11 | matches "Refused"; then good "/finding of the withheld sig answers a refusal"; else bad "/finding of the withheld sig was not a refusal"; fi
if chunk_text 13 12 | matches "verdict triage"; then good "/copy streams the triage command before its reply"; else bad "/copy chunks are missing or follow the reply"; fi
if chunk_text 14 13 | matches "/findings <bundle>"; then good "free text gets the command list, not an error"; else bad "free text did not get the command list"; fi

# The unique withheld body must not appear anywhere on the wire.
assert_file_nogrep "the withheld finding's text never reaches the wire" "$OUT" "$CANARY"

send "$(prompt 15 "sess_nope" "/bundles")"
await_reply 15
if jq -se 'any(.[]; .id == 15 and .error.code == -32002 and .error.data.sessionId == "sess_nope" and .error.data.code == "unknown-session")' <"$OUT" >/dev/null; then
  good "an unknown session is -32002 with data.sessionId set"
else
  bad "unknown session did not answer -32002 with data.sessionId"
fi

lines="$(wc -l <"$OUT" | tr -d ' ')"
docs="$(jq -s 'length' <"$OUT")"
if [ "$lines" = "$docs" ] && [ "$lines" -gt 0 ] && jq -se 'all(.[]; .jsonrpc == "2.0")' <"$OUT" >/dev/null; then
  good "stdout is $lines JSON-RPC 2.0 frames and nothing else"
else
  bad "stdout lines=$lines JSON docs=$docs (stray output?)"
fi

# Close stdin: the server exits 0, with no daemon left behind.
exec 3>&-
set +e
wait "$SERVER_PID"
status=$?
set -e
SERVER_PID=""
if [ "$status" -eq 0 ]; then good "stdin close exits 0"; else bad "exit $status (want 0)"; fi

eval_end
