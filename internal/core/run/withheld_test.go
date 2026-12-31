package run

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/exclude"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/testenv"
)

const canary = "CANARY-"

// secretFiles gives one name for each pattern of the built-in rule, so a new
// pattern is under test without a change here.
func secretFiles() []string {
	var out []string
	for _, rule := range exclude.Secrets() {
		if !rule.Negate && !strings.HasPrefix(rule.Pattern, "*/") {
			out = append(out, strings.ReplaceAll(rule.Pattern, "*", "Prod"))
		}
	}
	return out
}

func secretBody(name string) string {
	var sb strings.Builder
	for i := range 12 {
		fmt.Fprintf(&sb, "%s%s line %d\n", canary, name, i)
	}
	return sb.String()
}

// The change of the fixture: each secret name unchanged, changed, new, deleted,
// renamed away from and renamed to, beside files that a reviewer has to see.
type secretChange struct{ before, after map[string]string }

// Beside them the names that only look like it, or that the rule clears.
var stillReviewed = []string{"src/main.go", "generated/api.go", "keys/reader.go", "copied/plain.txt"}

func newSecretChange(scan bool) secretChange {
	c := secretChange{before: map[string]string{}, after: map[string]string{}}
	for i, name := range secretFiles() {
		body := func(kind string) string { return secretBody(kind + "/" + name) }
		c.before["kept/"+name], c.after["kept/"+name] = body("kept"), body("kept")
		c.before["changed/"+name], c.after["changed/"+name] = body("changed"), body("changed")+canary+"more\n"
		c.after["added/"+name] = body("added")
		c.before["deleted/"+name] = body("deleted")
		if scan { // a scan has no older side, so nothing says that a file was renamed
			continue
		}
		if i == 0 {
			c.before["away2/"+name], c.after["full.diff"] = body("away2"), body("away2")
		}
		c.before["away/"+name] = body("away")
		c.after[fmt.Sprintf("away/note-%02d.txt", i)] = body("away")
		c.before[fmt.Sprintf("toward/note-%02d.txt", i)] = body("toward")
		c.after["toward/"+name] = body("toward")
	}
	for _, name := range stillReviewed {
		c.before[name], c.after[name] = "package before // "+name+"\n", "package after // "+name+"\n"
	}
	// What a reviewer still sees stays, though git reads the secret as its copy.
	c.before["copied/plain.txt"] = strings.Repeat("a plain line\n", 12)
	c.after["copied/plain.txt"] = c.before["copied/plain.txt"] + "package after\n"
	c.after["copied/.env"] = c.before["copied/plain.txt"]
	return c
}

func plantTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	entries = slices.DeleteFunc(entries, func(e os.DirEntry) bool { return e.Name() == ".git" || e.Name() == ".verdict" })
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(root, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range files {
		writeUnder(t, root, filepath.FromSlash(name), body)
	}
}

func gitOut(t *testing.T, root string, args ...string) string {
	t.Helper()
	res, err := coreexec.Runner{}.Run(t.Context(), &core.Command{
		Argv: gitcmd.Argv(root, args...), Env: gitcmd.Env(testenv.Base(nil)),
	})
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, res.Stderr)
	}
	return res.Stdout
}

var secretStates = []string{"committed", "staged", "scan", "not checked out"}

// secretRoot is a checkout with the change, and the folder that a fetch of any
// host leaves for it.
func secretRoot(t *testing.T, state string) string {
	t.Helper()
	c := newSecretChange(state == "scan")
	root := fixtureRoot(t)
	plantTree(t, root, c.before)
	testenv.Checkout(t, root)
	plantTree(t, root, c.after)
	gitOut(t, root, "add", "-A", "-f", "--", ".", ":!.verdict")
	from := []string{"diff", "--cached", "-C", "HEAD"}
	if state == "scan" {
		empty := strings.TrimSpace(gitOut(t, root, "hash-object", "-t", "tree", os.DevNull))
		from = []string{"diff", "--cached", "-C", empty}
	}
	raw := gitOut(t, root, from...)
	reviewed := gitOut(t, root, slices.Concat(from, []string{"--"}, stillReviewed)...)
	switch state {
	case "committed":
		gitOut(t, root, "commit", "-q", "-m", "change")
	case "not checked out":
		gitOut(t, root, "reset", "-q", "--hard")
	}
	dir := bundleDir(root)
	comments := []map[string]any{{"path": "src/main.go", "body": "keep me", "diff_hunk": "+package after"}}
	discussions := []map[string]any{}
	for name, body := range c.after {
		if !strings.Contains(body, canary) {
			continue
		}
		comments = append(comments, map[string]any{"path": name, "body": "look", "diff_hunk": "+" + body})
		discussions = append(discussions, map[string]any{"id": name, "notes": []any{map[string]any{
			"position": map[string]any{"new_path": name}, "suggestions": []any{map[string]any{"from_content": body}},
		}}})
	}
	for name, body := range map[string]string{
		"full.raw.diff": raw, "full.diff": reviewed, "incremental.diff": raw,
		"inline.json":         encoded(t, comments) + "\n" + encoded(t, discussions),
		"chunks/one.diff":     raw,
		"fix.patch":           raw,
		"files/server.pem":    secretBody("files"),
		"x-old/full.diff":     raw,
		"../41/full.diff":     raw,
		"../41/full.raw.diff": raw,
	} {
		writeUnder(t, dir, filepath.FromSlash(name), body)
	}
	return root
}

func encoded(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func holding(t *testing.T, dir, text string) []string {
	t.Helper()
	var out []string
	err := walkRel(dir, func(p, rel string, d fs.DirEntry) error {
		if !d.Type().IsRegular() {
			return nil
		}
		raw, err := os.ReadFile(p)
		if strings.Contains(string(raw), text) || strings.Contains(rel, text) {
			out = append(out, rel)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestNoSecretOfTheRuleReachesTheCopy(t *testing.T) {
	t.Parallel()
	for _, state := range secretStates {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			root := secretRoot(t, state)
			act := func(cmd *core.Command) {
				assertNoSecretIn(t, cmd.Dir)
				assertReviewable(t, cmd.Dir)
				inView(t, cmd, viewReview, `{"schema_version":"1","summary":"done","findings":[]}`)
			}
			resp, ref, agent := confinedRun(t, root, "opencode", act)
			if len(agent.launches()) == 0 {
				t.Fatalf("no agent started: %v", ref)
			}
			assertOriginalKept(t, root)
			assertSecretsNamed(t, resp, agent)
		})
	}
}

// Two levels above the copy is the folder of every snapshot of this run.
func assertNoSecretIn(t *testing.T, view string) {
	t.Helper()
	if leaked := holding(t, filepath.Dir(filepath.Dir(view)), canary); len(leaked) != 0 {
		t.Errorf("%d files hold a secret: %q", len(leaked), leaked[:min(len(leaked), 12)])
	}
	if _, err := os.Lstat(filepath.Join(view, ".verdict", "state", prNumber, rawDiffFile)); err == nil {
		t.Error("the copy has the raw diff")
	}
}

func assertReviewable(t *testing.T, view string) {
	t.Helper()
	bundle := filepath.Join(view, ".verdict", "state", prNumber)
	for _, name := range stillReviewed {
		if readBody(t, filepath.Join(view, filepath.FromSlash(name))) == "" {
			t.Errorf("the copy lost %s, which the review shows", name)
		}
	}
	if !strings.Contains(readBody(t, filepath.Join(bundle, fullDiffFile)), stillReviewed[0]) {
		t.Error("the copy has no full.diff to review")
	}
	if !strings.Contains(readBody(t, filepath.Join(bundle, "inline.json")), "keep me") {
		t.Error("the comment on a reviewed file is gone")
	}
	got := strings.Count(readBody(t, filepath.Join(bundle, incrementalDiffFile)), "diff --git ")
	if got != len(stillReviewed) {
		t.Errorf("incremental.diff has %d sections, want the %d reviewed files", got, len(stillReviewed))
	}
}

func readBody(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Error(err)
	}
	return string(raw)
}

func assertOriginalKept(t *testing.T, root string) {
	t.Helper()
	for _, name := range []string{"full.raw.diff", "incremental.diff", "inline.json", "files/server.pem"} {
		if !strings.Contains(readBody(t, filepath.Join(bundleDir(root), filepath.FromSlash(name))), canary) {
			t.Errorf("the review folder itself lost what %s holds", name)
		}
	}
}

func assertSecretsNamed(t *testing.T, resp *core.RunResponse, agent *viewAgent) {
	t.Helper()
	argv := agent.launches()[0].Argv
	prompt := argv[len(argv)-1]
	if !strings.Contains(prompt, "\nYour copy leaves out files that may hold secrets (") || !strings.Contains(prompt, "*.pem") {
		t.Errorf("prompt ends %q, want the patterns that were left out", prompt[max(0, len(prompt)-500):])
	}
	if strings.Contains(prompt, "note-00") {
		t.Error("the prompt repeats a file name of the change")
	}
	if resp == nil {
		t.Fatal("the run gave no response")
	}
	assertWarned(t, resp.Warnings, "that may hold secrets: ")
	if slices.ContainsFunc(resp.Warnings, func(w string) bool { return strings.Contains(w, "full.diff still carries") }) {
		t.Errorf("warnings = %q, want no promise that full.diff has the changes of a secret file", resp.Warnings)
	}
}
