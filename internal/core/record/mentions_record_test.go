package recordcore_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/core"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/testkit"
	"github.com/stainless-code/verdict/internal/untrusted"
)

const mentionZWSP = "\u200b"

const mentionHead = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

const mentionDiff = "diff --git a/notes.txt b/notes.txt\nindex 1111111..2222222 100644\n" +
	"--- a/notes.txt\n+++ b/notes.txt\n@@ -1,3 +1,3 @@\n top\n-old line\n+new line\n bottom\n"

func mentionReviewJSON(t *testing.T, body string) string {
	t.Helper()
	return jq.NewObj(
		"schema_version", "1",
		"body", body,
		"approved", false,
		"comments", []any{},
	).MarshalPretty()
}

func mentionBundle(t *testing.T, slug, body string) string {
	t.Helper()
	t.Chdir(t.TempDir())
	dir := ".verdict/state/" + slug
	testkit.WriteFile(t, dir+"/source.json", `{"head_sha":"`+mentionHead+
		`","base_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","head_ref":"work"}`)
	testkit.WriteFile(t, dir+"/full.diff", mentionDiff)
	testkit.WriteFile(t, dir+"/hunks.tsv", hunks.Format(hunks.Parse(mentionDiff)))
	testkit.WriteFile(t, dir+"/review.json", mentionReviewJSON(t, body))
	seedControls(t, dir)
	return dir
}

func mergeMentionBody(t *testing.T, slug, body string) string {
	t.Helper()
	dir := mentionBundle(t, slug, body)
	review, raw, err := recordcore.LoadReview(dir, dir+"/review.json")
	if err != nil {
		t.Fatalf("load review: %v", err)
	}
	snap, ref := controls.Gate(dir, readcommon.BundleBase(dir, nil))
	if ref != nil {
		t.Fatalf("controls gate: %v", ref)
	}
	c := &testkit.Collector{}
	res, merr := recordcore.Merge(t.Context(), testRuntime(c), &recordcore.MergeParams{
		Dir:          dir,
		Prov:         "local",
		HeadFull:     mentionHead,
		Review:       review,
		ReviewRaw:    raw,
		Root:         ".",
		RepoRoot:     ".",
		FindingsFile: dir + "/findings.json",
		DryRun:       true,
		Effective:    core.Defaults(),
		Repo:         "acme/app",
		Pr:           slug,
		Cmd:          "record",
		Controls:     snap,
		InputChecked: true,
	})
	if merr != nil {
		t.Fatalf("Merge: %v", merr)
	}
	return res.Body
}

func mentionBody() string {
	return "> [!IMPORTANT]\n> Ping @alice about the retry loop before merging.\n\n" +
		"### Ask @alice-b2\n\nWrite to user@example.com, not `@carol`:\n\n" +
		"```go\nnotify(@dave)\n```\n"
}

func TestMergeNeutralizesMentionsOnce(t *testing.T) {
	merged := mergeMentionBody(t, "local-mention-merge", mentionBody())
	if strings.Contains(merged, "@alice") {
		t.Errorf("merged body still carries a live mention:\n%s", merged)
	}
	for _, want := range []string{
		"Ping @" + mentionZWSP + "alice about the retry loop",
		"### Ask @" + mentionZWSP + "alice-b2",
		"user@example.com",
		"`@carol`",
	} {
		if !strings.Contains(merged, want) {
			t.Errorf("merged body misses %q:\n%s", want, merged)
		}
	}
	if again := untrusted.NeutralizeMentions(merged); again != merged {
		t.Errorf("re-scanning the recorded body changed it:\nfirst:\n%s\nsecond:\n%s", merged, again)
	}
}

func TestRecordNeutralizesBodyMentions(t *testing.T) {
	bundle(t, "local-mention",
		`{"schema_version":"1","body":"Ping @alice about the retry loop.","approved":false,`+
			`"comments":[{"path":"notes.txt","line":2,"side":"RIGHT","body":"Ping @alice-b2 about retry."}]}`)
	c := &testkit.Collector{}
	if _, ref := recordcore.Run(context.Background(), recordRequest(t, c, "local-mention")); ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	raw, err := os.ReadFile(".verdict/state/local-mention/findings.json")
	if err != nil {
		t.Fatalf("read findings.json: %v", err)
	}
	stored := string(raw)
	if !strings.Contains(stored, "Ping @"+mentionZWSP+"alice-b2") {
		t.Errorf("findings.json misses the escaped finding mention:\n%s", stored)
	}
	if strings.Contains(stored, "@alice") {
		t.Errorf("findings.json still carries a live mention:\n%s", stored)
	}
}

const mentionCommentBody = "Ping @bob-abc about the retry loop; write to user@example.com.\n"

const mentionSuggestion = "notify(@dave)\n"

func mergeMentionEntry(t *testing.T, slug, commentBody string) string {
	t.Helper()
	dir := mentionBundle(t, slug, "prose only")
	testkit.WriteFile(t, dir+"/review.json", jq.NewObj(
		"schema_version", "1",
		"body", "prose only",
		"approved", false,
		"comments", []any{jq.NewObj(
			"path", "notes.txt",
			"heading", "top",
			"line", 3,
			"side", "RIGHT",
			"body", commentBody,
			"suggestion", mentionSuggestion,
		)},
	).MarshalPretty())
	review, raw, err := recordcore.LoadReview(dir, dir+"/review.json")
	if err != nil {
		t.Fatalf("load review: %v", err)
	}
	snap, ref := controls.Gate(dir, readcommon.BundleBase(dir, nil))
	if ref != nil {
		t.Fatalf("controls gate: %v", ref)
	}
	res, merr := recordcore.Merge(t.Context(), testRuntime(&testkit.Collector{}), &recordcore.MergeParams{
		Dir: dir, Prov: "local", HeadFull: mentionHead, Review: review,
		ReviewRaw: raw, Root: ".", RepoRoot: ".",
		FindingsFile: dir + "/findings.json", DryRun: true,
		Effective: core.Defaults(), Repo: "acme/app", Pr: slug,
		Cmd: "record", Controls: snap, InputChecked: true,
	})
	if merr != nil {
		t.Fatalf("Merge: %v", merr)
	}
	return jq.NewObj("entries", res.Entries).MarshalPretty()
}

func TestRecordNeutralizesFindingBodies(t *testing.T) {
	blob := mergeMentionEntry(t, "local-mention-finding", mentionCommentBody)
	if strings.Contains(blob, "@bob-abc") {
		t.Errorf("finding body still carries a live mention:\n%s", blob)
	}
	if !strings.Contains(blob, "Ping @"+mentionZWSP+"bob-abc about the retry loop") {
		t.Errorf("finding body misses the escaped mention:\n%s", blob)
	}
	if !strings.Contains(blob, "user@example.com") {
		t.Errorf("finding body lost the address that is not a mention:\n%s", blob)
	}
	if !strings.Contains(blob, "notify(@dave)") || strings.Contains(blob, "notify(@\u200bdave)") {
		t.Errorf("suggestion bytes changed; a suggestion is code:\n%s", blob)
	}
}

func TestRecordFindingSignatureCoversTheEscape(t *testing.T) {
	raw := mergeMentionEntry(t, "local-mention-sig-raw", mentionCommentBody)
	escaped := mergeMentionEntry(t, "local-mention-sig-esc",
		"Ping @"+mentionZWSP+"bob-abc about the retry loop; write to user@example.com.\n")
	if raw != escaped {
		t.Errorf("raw and pre-escaped input diverge, so the signature does not cover the escape:\nraw:\n%s\nescaped:\n%s", raw, escaped)
	}
	if again := untrusted.NeutralizeMentions(mentionCommentBody); again != "Ping @"+mentionZWSP+"bob-abc about the retry loop; write to user@example.com.\n" {
		t.Errorf("second pass changed the body: %q", again)
	}
}
