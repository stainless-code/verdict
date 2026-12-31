//go:build unix

package run

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// saying is what an agent prints on stdout in its machine format when text is
// its answer.
var saying = map[string]func(quoted string) string{
	"claude": func(q string) string {
		return `{"type":"result","subtype":"success","is_error":true,"result":` + q + `,"total_cost_usd":0.25}` + "\n"
	},
	"codex": func(q string) string {
		return `{"type":"thread.started","thread_id":"t"}` + "\n" +
			`{"type":"item.completed","item":{"id":"i","type":"agent_message","text":` + q + `}}` + "\n"
	},
	"opencode": func(q string) string {
		return `{"type":"text","part":{"id":"p","type":"text","text":` + q + `}}` + "\n"
	},
	"pi": func(q string) string {
		return `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":` + q + `}],"stopReason":"stop"}}` + "\n"
	},
}

func quoted(t *testing.T, text string) string {
	t.Helper()
	raw, err := json.Marshal(text)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

type way struct{ agent, finders, mode string }

// everyWay is each agent with a machine format, with one finder and with two,
// and with either stream written first.
func everyWay() []way {
	var ways []way
	for agent := range saying {
		ways = append(ways,
			way{agent, "1", "diagnostic"}, way{agent, "1", "diagnostic, stderr first"},
			way{agent, "2", "diagnostic"}, way{agent, "2", "diagnostic, stderr first"})
	}
	return ways
}

func (w way) name() string { return w.agent + ", " + w.finders + " finder(s), " + w.mode }

// failedSaying runs an agent that fails, and returns the whole of what the
// reader sees and of what verdict records for people.
func failedSaying(t *testing.T, w way, stdout, stderr string) (message, tail string) {
	t.Helper()
	agent, finders, mode := w.agent, w.finders, w.mode
	f := newFixture(t)
	f.plantAs(t, agent, mode)
	seedControls(t, f)
	writeFile(t, filepath.Join(f.dir, "PR.json"), `{"headRefOid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`)
	writeFile(t, filepath.Join(f.dir, "procedure.md"), "authoritative procedure")
	t.Setenv("FAKE_ARGV", "")
	t.Setenv("FAKE_STDOUT", stdout)
	t.Setenv("FAKE_STDERR", stderr)
	_, out, diag := runVerb(t, f, "--finders", finders, "--agent", agent, "--allow-unsandboxed-review", "--allow-agent-shell",
		"--allow-agent-tooling", "--json")
	if !strings.Contains(out, " exited 7") {
		t.Fatalf("the agent did not fail as planned:\n%s%s", out, diag)
	}
	dir := f.dir
	if finders == "2" {
		dir = filepath.Join(f.dir, "x-finder-1")
	}
	tail, ok := launcherRecord(t, dir)["output_tail"].(string)
	if !ok {
		t.Error("launcher.json records no output_tail")
	}
	return out + diag, tail
}

func TestAFailedAgentShowsItsAnswerAndItsReason(t *testing.T) {
	const answer, reason = "I could not continue.", "ERROR: Invalid API key or expired login"
	for _, w := range everyWay() {
		t.Run(w.name(), func(t *testing.T) {
			message, tail := failedSaying(t, w, saying[w.agent](quoted(t, answer)), reason+"\n")
			for _, text := range []string{message, tail} {
				assertShows(t, text, answer, reason)
				assertHidden(t, text, "total_cost_usd", "message_end")
			}
		})
	}
}

func assertShows(t *testing.T, diag string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(diag, want) {
			t.Errorf("the message lacks %q:\n%s", want, diag)
		}
	}
}

func assertHidden(t *testing.T, text string, hidden ...string) {
	t.Helper()
	for _, part := range hidden {
		if strings.Contains(text, part) {
			t.Errorf("%q is readable:\n%s", part, text)
		}
	}
}

// A secret keeps no line of its own in JSON: it stands behind a literal \n, or
// is itself escaped.
func TestAFailedAgentPrintsNoSecret(t *testing.T) {
	const (
		token    = "ghp_abcdefghijklmnopqrstuvwxyz0123456789"
		password = `pa"ss\word<4711>`
	)
	t.Setenv("MY_PASSWORD", password)
	answer := "I tried:\n" + token + "\n" + password + "\nand gave up."
	hidden := []string{token, token[4:], password, `pa\"ss`, "word<4711>", `4711`}
	for _, w := range everyWay() {
		t.Run(w.name(), func(t *testing.T) {
			for name, stdout := range shapesOf(t, w, answer) {
				message, tail := failedSaying(t, w, stdout, "one line, and "+quoted(t, answer)+"\n")
				t.Log(name)
				assertHidden(t, message+tail, hidden...)
				assertShows(t, message, "one line, and")
			}
		})
	}
}

// shapesOf is what an agent can leave on stdout: its record, and in one of the
// ways also what is no record or only the beginning of one.
func shapesOf(t *testing.T, w way, answer string) map[string]string {
	t.Helper()
	whole := saying[w.agent](quoted(t, answer))
	if w.finders != "1" || w.mode != "diagnostic" {
		return map[string]string{"whole": whole}
	}
	return map[string]string{
		"whole": whole, "cut short": whole[:strings.LastIndex(whole, "and gave")],
		"not the documented shape": `{"kind":"other","text":` + quoted(t, answer) + "}\n",
		"a JSON log on lines":      "{\n  \"error\": " + quoted(t, answer) + "\n}\n",
	}
}

// The failure some CLIs only name in their stream is a reason too.
func TestAFailureNamedInTheStreamIsShown(t *testing.T) {
	const reason = "stream disconnected before completion"
	for agent, stdout := range map[string]string{
		"claude": `{"type":"result","subtype":"error_max_turns","is_error":true,"total_cost_usd":1,"errors":["` + reason + `"]}`,
		"codex": `{"type":"error","message":"` + reason + `"}` + "\n" +
			`{"type":"turn.failed","error":{"message":"` + reason + `"}}`,
		"opencode": `{"type":"error","error":{"name":"APIError","data":{"message":"` + reason + `"}}}`,
		"pi": `{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":"error","errorMessage":"` + reason +
			`"}}`,
	} {
		t.Run(agent, func(t *testing.T) {
			message, tail := failedSaying(t, way{agent, "1", "diagnostic"}, stdout+"\n", "")
			if strings.TrimSpace(tail) != reason && agent != "pi" || strings.Count(tail, reason) != 1 {
				t.Errorf("output_tail = %q, want the reason once and in words", tail)
			}
			assertShows(t, message, "agent: "+reason)
		})
	}
}

// One line can be longer than what is kept of stderr. Its end says why.
func TestAFailedAgentShowsTheEndOfALongLine(t *testing.T) {
	const reason = "ERROR: Invalid API key or expired login"
	message, tail := failedSaying(t, way{"claude", "1", "diagnostic"}, "", strings.Repeat("retrying, ", 9000)+reason)
	assertShows(t, message, reason)
	assertShows(t, tail, reason)
}
