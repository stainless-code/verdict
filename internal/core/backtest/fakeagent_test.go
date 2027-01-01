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

const (
	fakeAgentEnv     = "VERDICT_TEST_FAKE_AGENT"
	fakeAgentLogEnv  = "VERDICT_TEST_FAKE_AGENT_LOG"
	fakeAgentCostEnv = "VERDICT_TEST_FAKE_AGENT_COST"
)

const fakeSleep = 2 * time.Minute

const fakeSummary = "This line is worth a second look in the historical diff."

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

type fakeReceipt struct {
	Hunk  string `json:"hunk"`
	Quote string `json:"quote"`
}

type fakeReviewDoc struct {
	SchemaVersion string        `json:"schema_version"`
	Summary       string        `json:"summary"`
	Findings      []fakeComment `json:"findings"`
	Receipts      []fakeReceipt `json:"receipts,omitempty"`
}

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
	case "measured": // the price stands in the output alone, as with the real claude
		fmt.Print(fakeResult(prior))
		return fakeReview(artifact)
	case "measured-exit":
		fmt.Print(fakeResult(prior))
		return 7
	case "estimate-exit": // an estimate of its own, and no review
		return max(7, fakeEstimate(artifact, prior))
	case "sleep":
		time.Sleep(fakeSleep)
		return 0
	case "exit":
		fmt.Fprintln(os.Stderr, "fake agent: the model refused the request")
		return 7
	default:
		return 0
	}
}

func fakeContent(dir string) string {
	return contentPrint(func(name string) ([]byte, bool) {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		return raw, err == nil
	})
}

var contentFiles = []string{"a.txt", "b.txt"}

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

func fakeArgvTail() string {
	if len(os.Args) < 2 {
		return ""
	}
	args := slices.Clone(os.Args[:len(os.Args)-1])
	args[0] = filepath.Base(args[0])
	return strings.Join(args, " ")
}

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

func fakeDiff(dir string) *evidence.DiffIndex {
	raw, err := os.ReadFile(filepath.Join(dir, "full.diff"))
	if err != nil {
		return nil
	}
	return evidence.IndexDiff(raw)
}

func fakeResult(launch int) string {
	return `{"type":"result","subtype":"success","is_error":false,"result":"done","total_cost_usd":` +
		fakePrice(os.Getenv(fakeAgentCostEnv), launch) + `}`
}

func fakeReview(artifact string) int {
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
	return 0
}

func fakeWrite(artifact string, launch int) int {
	if code := fakeReview(artifact); code != 0 {
		return code
	}
	return fakeEstimate(artifact, launch)
}

func fakeEstimate(artifact string, launch int) int {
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
