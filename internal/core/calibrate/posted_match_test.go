package calibratecore

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

const (
	matchSig    = "c111111111111111111111111111111111111111"
	matchMarker = "<!-- verdict-finding sig=" + matchSig + " -->"
	// matchPosted is the comment post writes for matchEntry, byte for byte.
	matchPosted  = "Claim with enough substance.\n\nSources used: kb/rule.md\n\n" + matchMarker
	matchHeadOld = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	matchHeadNew = "cccccccccccccccccccccccccccccccccccccccc"
)

type matchComment struct {
	body string
	mine bool
}

type matchThread struct {
	comments []matchComment
	resolved bool
}

type matchHost struct {
	provider string
	// compare overrides the GitLab compare answer.
	compare string
	threads []matchThread
}

func (h matchHost) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	line := strings.Join(cmd.Argv, " ")
	switch {
	case strings.HasPrefix(line, "gh api graphql"):
		return reply(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
			"reviewThreads": map[string]any{"pageInfo": map[string]any{"hasNextPage": false}, "nodes": h.githubNodes()},
		}}}})
	case strings.HasPrefix(line, "gh pr view"):
		return reply(map[string]any{"headRefOid": matchHeadNew, "state": "OPEN"})
	case strings.HasPrefix(line, "gh api repos/acme/app/compare/"):
		return reply([]any{"notes.txt"})
	case line == "glab api user":
		return reply(map[string]any{"username": "me"})
	case strings.Contains(line, "/discussions"):
		return reply(h.gitlabDiscussions())
	case strings.Contains(line, "/repository/compare") && h.compare != "":
		return core.Result{Stdout: h.compare}, nil
	case strings.Contains(line, "/repository/compare"):
		return reply(map[string]any{"diffs": []any{map[string]any{"new_path": "notes.txt"}}})
	case strings.HasPrefix(line, "glab api projects/"):
		return reply(map[string]any{"sha": matchHeadNew, "state": "opened"})
	}
	return core.Result{ExitCode: 1}, os.ErrNotExist
}

func reply(doc any) (core.Result, error) {
	raw, err := json.Marshal(doc)
	return core.Result{Stdout: string(raw)}, err
}

func (h matchHost) githubNodes() []any {
	nodes := make([]any, 0, len(h.threads))
	for _, th := range h.threads {
		comments := make([]any, 0, len(th.comments))
		for _, c := range th.comments {
			comments = append(comments, map[string]any{"body": c.body, "path": "notes.txt", "viewerDidAuthor": c.mine})
		}
		nodes = append(nodes, map[string]any{"isResolved": th.resolved, "path": "notes.txt", "comments": map[string]any{"nodes": comments}})
	}
	return nodes
}

func (h matchHost) gitlabDiscussions() []any {
	out := make([]any, 0, len(h.threads))
	for _, th := range h.threads {
		notes := make([]any, 0, len(th.comments))
		for _, c := range th.comments {
			author := "someone-else"
			if c.mine {
				author = "me"
			}
			notes = append(notes, map[string]any{
				"body": c.body, "system": false, "resolvable": true, "resolved": th.resolved,
				"author": map[string]any{"username": author}, "position": map[string]any{"new_path": "notes.txt"},
			})
		}
		out = append(out, map[string]any{"id": "d", "notes": notes})
	}
	return out
}

// calibrateOne runs the real verb over a one-finding bundle and reports that
// finding's outcome and detail.
func calibrateOne(t *testing.T, host matchHost, sig string) (string, string) {
	t.Helper()
	root := writeMatchBundle(t, host.provider, sig)
	resp, ref := Run(t.Context(), &Request{
		Runtime: &core.Runtime{Commander: host}, Repo: "acme/app", Pr: "7", RepoRoot: root,
	})
	if ref != nil {
		t.Fatalf("calibrate refused: %s %s", ref.Code, ref.Message)
	}
	outcomes := resp.Data.live.outcomes
	if len(outcomes) != 1 {
		t.Fatalf("outcomes = %d, want 1", len(outcomes))
	}
	return outcomes[0].result, outcomes[0].detail
}

// writeMatchBundle writes the one-finding bundle and returns its repo root.
func writeMatchBundle(t *testing.T, provider, sig string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, ".verdict", "state", "7")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	entry := map[string]any{
		"kind": "inline", "path": "notes.txt", "side": "RIGHT", "line": 2, "anchored": true,
		"body": "Claim with enough substance.", "suggestion": nil, "sources": []any{"kb/rule.md"},
		"severity": "important", "status": "open", "sig_version": "1",
	}
	if sig != "" {
		entry["sig"] = sig
	}
	writeJSON := func(name string, doc any) {
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeJSON("findings.json", []any{entry})
	writeJSON("post.json", map[string]any{"review": map[string]any{"id": 7}, "head": matchHeadOld})
	if provider == "gitlab" {
		writeJSON("PR.json", map[string]any{"provider": "gitlab"})
	}
	return root
}

type matchCase struct {
	name    string
	sig     string
	result  string
	detail  string
	threads []matchThread
}

func matchCases() []matchCase {
	own := func(body string, resolved bool) matchThread {
		return matchThread{resolved: resolved, comments: []matchComment{{body: body, mine: true}}}
	}
	foreign := func(body string) matchThread {
		return matchThread{resolved: true, comments: []matchComment{{body: body}}}
	}
	return []matchCase{
		{
			name: "comment as post writes it", sig: matchSig,
			threads: []matchThread{own(matchPosted, true)},
			result:  "fixed", detail: "thread resolved + cited file changed since review head",
		},
		{
			name: "edited text keeps its marker", sig: matchSig,
			threads: []matchThread{own("Reworded by hand.\n\n"+matchMarker, false)},
			result:  "open", detail: "thread still open",
		},
		{
			name: "marker planted by another account", sig: matchSig,
			threads: []matchThread{foreign(matchPosted)},
			result:  "unknown", detail: "only another account's comment matches",
		},
		{
			name: "marker on a reply is not the finding's thread", sig: matchSig,
			threads: []matchThread{{resolved: true, comments: []matchComment{{body: "Unrelated."}, {body: matchPosted, mine: true}}}},
			result:  "unknown", detail: "comment not found live",
		},
		{
			name: "a resolved duplicate does not hide an open one", sig: matchSig,
			threads: []matchThread{own(matchPosted, true), own(matchPosted, false)},
			result:  "open", detail: "thread still open",
		},
		{
			name: "entry without a sig matches the exact body", sig: "",
			threads: []matchThread{own("Claim with enough substance.\n\nSources used: kb/rule.md", true)},
			result:  "fixed", detail: "thread resolved + cited file changed since review head",
		},
		{
			name: "entry without a sig ignores a different body", sig: "",
			threads: []matchThread{own("Claim with enough substance, reworded.", true)},
			result:  "unknown", detail: "comment not found live",
		},
	}
}

// TestCalibrateMatchesPostedComments pins which live thread settles a posted
// finding: verdict's marker on a root comment this account wrote, whatever the
// rest of the body says.
func TestCalibrateMatchesPostedComments(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"github", "gitlab"} {
		for _, tt := range matchCases() {
			t.Run(provider+"/"+tt.name, func(t *testing.T) {
				t.Parallel()
				assertMatch(t, provider, &tt)
			})
		}
	}
}

func assertMatch(t *testing.T, provider string, tt *matchCase) {
	t.Helper()
	result, detail := calibrateOne(t, matchHost{provider: provider, threads: tt.threads}, tt.sig)
	if result != tt.result || detail != tt.detail {
		t.Errorf("outcome = %s (%s), want %s (%s)", result, detail, tt.result, tt.detail)
	}
}

// TestCalibrateWarnsOnACompareWithNoDiffList: an answer that lists no diffs is
// not a change that touched no file.
func TestCalibrateWarnsOnACompareWithNoDiffList(t *testing.T) {
	t.Parallel()
	root := writeMatchBundle(t, "gitlab", matchSig)
	resp, ref := Run(t.Context(), &Request{
		Runtime: &core.Runtime{Commander: matchHost{provider: "gitlab", compare: `{"message":"nope"}`}},
		Repo:    "acme/app", Pr: "7", RepoRoot: root,
	})
	if ref != nil {
		t.Fatalf("calibrate refused: %s %s", ref.Code, ref.Message)
	}
	if !slices.ContainsFunc(resp.Warnings, func(w string) bool { return strings.HasPrefix(w, "compare unavailable") }) {
		t.Errorf("warnings = %q; want the compare named as unavailable", resp.Warnings)
	}
}
