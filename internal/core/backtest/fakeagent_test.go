package backtest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/evidence"
)

// The replay tests spawn a real child through the production launcher. No real
// agent CLI and no model is ever invoked: this test binary is linked into a
// PATH directory under an agent's name and switched into fake mode by an
// environment variable, so the child observes the exact argv, cwd, checkout
// head, and directive a real agent would.
const (
	fakeAgentEnv     = "VERDICT_TEST_FAKE_AGENT"
	fakeAgentLogEnv  = "VERDICT_TEST_FAKE_AGENT_LOG"
	fakeAgentCostEnv = "VERDICT_TEST_FAKE_AGENT_COST"
)

// fakeSleep outlives any test's --timeout and however long a loaded machine
// takes to deliver a cancel, so the watchdog or the cancel is what ends the
// launch, never the stub. It elapses only when neither kill works.
const fakeSleep = 2 * time.Minute

// fakeSummary is the optional prose the review document carries. The record
// path renders the body from the findings, so the summary never has to carry a
// Basis line or a section heading.
const fakeSummary = "This line is worth a second look in the historical diff."

// fakeComment is one inline comment, anchored on the bundle's own diff.
type fakeComment struct {
	Path       string `json:"path"`
	Side       string `json:"side"`
	Body       string `json:"claim"`
	Quote      string `json:"quote"`
	Confidence string `json:"confidence"`
	Severity   string `json:"severity"`
	Rigor      string `json:"rigor"`
	Line       int    `json:"line"`
}

// fakeReceipt is one read receipt: the hunk row the fake agent read and a line
// quoted from it.
type fakeReceipt struct {
	Hunk  string `json:"hunk"`
	Quote string `json:"quote"`
}

// fakeReviewDoc is the review the fake agent writes.
type fakeReviewDoc struct {
	SchemaVersion string        `json:"schema_version"`
	Summary       string        `json:"summary"`
	Findings      []fakeComment `json:"findings"`
	Receipts      []fakeReceipt `json:"receipts,omitempty"`
}

// fakeAgentMain is the child's side of the contract: it appends one line naming
// its cwd, the artifact the directive asked for, its checkout head, and its own
// argv, then behaves as the planted mode asked.
func fakeAgentMain(mode string) int {
	directive := os.Args[len(os.Args)-1]
	artifact := fakeArtifact(directive)
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake agent: getwd:", err)
		return 90
	}
	line := cwd + "\t" + artifact + "\t" + fakeArgvTail() + "\t" + fakeContent(cwd) + "\n"
	prior, code := fakeAppendLog(line)
	if code != 0 {
		return code
	}
	switch mode {
	case "write":
		return fakeWrite(artifact, prior)
	case "sleep":
		time.Sleep(fakeSleep)
		return 0
	case "exit":
		fmt.Fprintln(os.Stderr, "fake agent: the model refused the request")
		return 7
	default: // "silent": exit 0 and write nothing
		return 0
	}
}

// fakeContent fingerprints the tree the launcher started the agent in by the
// files the fixture's candidates change, so a test proves the tree is the
// candidate's historical head, not today's. The review snapshot has no git
// history to ask: it holds the content alone.
func fakeContent(dir string) string {
	return contentPrint(func(name string) ([]byte, bool) {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		return raw, err == nil
	})
}

// contentFiles are the files whose bytes tell the fixture's commits apart.
var contentFiles = []string{"a.txt", "b.txt"}

// contentPrint is the fingerprint of contentFiles as read reads them.
func contentPrint(read func(name string) ([]byte, bool)) string {
	h := sha256.New()
	for _, name := range contentFiles {
		raw, ok := read(name)
		if !ok {
			raw = []byte("<absent>")
		}
		fmt.Fprintf(h, "%s\x00%s\x00", name, raw)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// fakeArgvTail renders the launch's own arguments without the directive, whose
// newlines would split one launch across log lines.
func fakeArgvTail() string {
	if len(os.Args) < 2 {
		return ""
	}
	args := slices.Clone(os.Args[:len(os.Args)-1])
	// The test resolves the agent to its planted path before spawning, so the
	// child reports the name the launcher asked for, as a real agent's argv[0]
	// would read when the shell resolved it.
	args[0] = filepath.Base(args[0])
	return strings.Join(args, " ")
}

// fakeAppendLog appends one line to the planted log, returning how many
// launches it already held so a planted price list can price each one.
func fakeAppendLog(line string) (int, int) {
	path := os.Getenv(fakeAgentLogEnv)
	if path == "" {
		return 0, 0
	}
	prior := 0
	if raw, err := os.ReadFile(path); err == nil {
		prior = strings.Count(string(raw), "\n")
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake agent: open log:", err)
		return 0, 91
	}
	if _, err := f.WriteString(line); err != nil {
		fmt.Fprintln(os.Stderr, "fake agent: write log:", err)
		return 0, 92
	}
	if err := f.Close(); err != nil {
		fmt.Fprintln(os.Stderr, "fake agent: close log:", err)
		return 0, 93
	}
	return prior, 0
}

// fakePrice picks one launch's planted price: one value prices every launch, a
// comma-separated list prices them in launch order.
func fakePrice(raw string, launch int) string {
	if raw == "" {
		return ""
	}
	prices := strings.Split(raw, ",")
	if launch >= 0 && launch < len(prices) {
		return prices[launch]
	}
	return prices[len(prices)-1]
}

// fakeArtifact extracts the review path from the launcher's directive: the
// first write names it before " FIRST with {", and a later stage names it
// between "Update " and " in place:".
func fakeArtifact(directive string) string {
	const firstOpen, firstClose = "Write ", " FIRST with {"
	if _, rest, ok := strings.Cut(directive, firstOpen); ok {
		if artifact, _, found := strings.Cut(rest, firstClose); found {
			return artifact
		}
	}
	const updateOpen, updateClose = "Update ", " in place:"
	if _, rest, ok := strings.Cut(directive, updateOpen); ok {
		if artifact, _, found := strings.Cut(rest, updateClose); found {
			return artifact
		}
	}
	return ""
}

// fakeComments anchors one inline comment on the first hunk of the bundle's own
// diff that adds a line, quoting that line byte for byte: the review proves
// which historical diff it read, and its quote matches the bytes it read.
func fakeComments(dir string) []fakeComment {
	anchor, ok := fakeAnchor(dir)
	if !ok {
		return nil
	}
	return []fakeComment{{
		Path: anchor.File, Line: anchor.NewStart, Side: "RIGHT", Body: "Nit: rename this line.",
		Quote: anchor.NewLines[0], Severity: "informational", Rigor: "walked",
	}}
}

// fakeAnchor returns the first hunk of the bundle's diff that adds a line.
func fakeAnchor(dir string) (*evidence.DiffHunk, bool) {
	diff := fakeDiff(dir)
	if diff == nil {
		return nil, false
	}
	for _, key := range diff.ReceiptKeys(nil) {
		hunk, ok := diff.HunkByKey(key)
		if ok && len(hunk.NewLines) > 0 {
			return hunk, true
		}
	}
	return nil, false
}

// fakeReceipts receipts every changed hunk of the bundle's diff, each quoting a
// line of the side it changes: the receipts a review without a gating finding
// needs before it can approve.
func fakeReceipts(dir string) []fakeReceipt {
	diff := fakeDiff(dir)
	if diff == nil {
		return nil
	}
	var out []fakeReceipt
	for _, key := range diff.ReceiptKeys(nil) {
		if quote, ok := firstQuotedLine(diff, key); ok {
			out = append(out, fakeReceipt{Hunk: key, Quote: quote})
		}
	}
	return out
}

// firstQuotedLine returns the line one hunk quotes: its first NEW line, or its
// first OLD line when the hunk only removes.
func firstQuotedLine(diff *evidence.DiffIndex, key string) (string, bool) {
	hunk, ok := diff.HunkByKey(key)
	if !ok {
		return "", false
	}
	lines := hunk.NewLines
	if len(lines) == 0 {
		lines = hunk.OldLines
	}
	if len(lines) == 0 {
		return "", false
	}
	return lines[0], true
}

// fakeDiff indexes the bundle's own diff, or reports that it read none.
func fakeDiff(dir string) *evidence.DiffIndex {
	raw, err := os.ReadFile(filepath.Join(dir, "full.diff"))
	if err != nil {
		return nil
	}
	return evidence.IndexDiff(raw)
}

// fakeWrite writes the review into the bundle the directive named and, when a
// price is planted, the agent-reported cost beside it.
func fakeWrite(artifact string, launch int) int {
	if artifact == "" {
		fmt.Fprintln(os.Stderr, "fake agent: the directive names no artifact")
		return 94
	}
	if err := os.MkdirAll(filepath.Dir(artifact), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "fake agent: create bundle:", err)
		return 95
	}
	comments := fakeComments(filepath.Dir(artifact))
	review, err := json.Marshal(fakeReviewDoc{
		SchemaVersion: "1",
		Findings:      fakeFindingComments(comments),
		Summary:       fakeSummary,
		Receipts:      fakeReceipts(filepath.Dir(artifact)),
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake agent: render review:", err)
		return 96
	}
	if err := os.WriteFile(artifact, review, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "fake agent: write review:", err)
		return 96
	}
	price := fakePrice(os.Getenv(fakeAgentCostEnv), launch)
	if price == "" {
		return 0
	}
	body := `{"schema_version":"2","est_usd":` + price + `,"models":[{"name":"fake","input_tokens":10,"output_tokens":5}]}`
	if err := os.WriteFile(filepath.Join(filepath.Dir(artifact), "cost.json"), []byte(body), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "fake agent: write cost:", err)
		return 97
	}
	return 0
}

func fakeFindingComments(comments []fakeComment) []fakeComment {
	for i := range comments {
		if comments[i].Quote == "" {
			comments[i].Quote = comments[i].Body
		}
		if comments[i].Confidence == "" {
			comments[i].Confidence = "high"
		}
	}
	return comments
}
