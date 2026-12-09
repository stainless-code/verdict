package readycore

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/textproto"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/curlauth"
	"github.com/stainless-code/verdict/internal/jq"
)

const (
	waitReadCode = "pr-read-failed"
	waitMerged   = "MERGED"
)

// WaitSnapshot is one observation.
type WaitSnapshot struct {
	State       string `json:"state"`
	Head        string `json:"head"`
	Reviews     string `json:"reviews"`
	Threads     string `json:"threads"`
	Checks      string `json:"checks"`
	ChecksKnown bool   `json:"checks_known"`
	ChecksDone  bool   `json:"checks_done"`
	ChecksGreen bool   `json:"checks_green"`
}

// WaitProbe retains only an invocation-local conditional response cache.
type WaitProbe struct {
	cached map[string]any
	etag   string
}

// waitIncompleteError marks a read whose torn or disagreeing state a later
// observation can complete. It unwraps to the refusal a one-shot read reports.
type waitIncompleteError struct{ refusal *core.RefusalError }

func (e *waitIncompleteError) Error() string { return e.refusal.Error() }

func (e *waitIncompleteError) Unwrap() error { return e.refusal }

func incompleteRead() *waitIncompleteError { return &waitIncompleteError{refusal: waitReadFailed()} }

// waitHosts is the implementation side of the pr-wait host table; a test pins
// its keys to core.PRWaitProviders so the two cannot drift.
var waitHosts = map[string]func(*WaitProbe, context.Context, *core.ReadRequest, string) (*WaitSnapshot, error){
	providerGitHub:    (*WaitProbe).github,
	providerGitLab:    (*WaitProbe).gitlab,
	providerBitbucket: (*WaitProbe).bitbucket,
	providerForgejo:   (*WaitProbe).forgejo,
	providerAzure:     (*WaitProbe).azure,
}

// waitUnsupported refuses a host with no live reads, naming the ones that have
// them, before any host command runs.
func waitUnsupported(provider string) *core.RefusalError {
	return &core.RefusalError{Code: "provider-unimplemented", Message: core.Msgf("pr-wait has no live reads for %s"+
		" — supported hosts: %s", provider, strings.Join(core.PRWaitProviders(), ", "))}
}

// Read reads a complete observation without writing local files. Hosts the
// table does not carry refuse explicitly, before executing any host command.
// A [*waitIncompleteError] comes back for a state a retry can complete;
// everything else is a hard refusal.
func (p *WaitProbe) Read(ctx context.Context, req *core.ReadRequest, provider, until string) (*WaitSnapshot, error) {
	read, ok := waitHosts[provider]
	if !ok {
		return nil, waitUnsupported(provider)
	}
	return read(p, ctx, req, until)
}

func (p *WaitProbe) github(ctx context.Context, req *core.ReadRequest, until string) (*WaitSnapshot, error) {
	live, ref := p.pull(ctx, req)
	if ref != nil {
		return nil, ref
	}
	raw, _, ok := coreexec.Gh(ctx, req.Commander, "pr", "view", req.Pr, "--repo", req.Repo, "--json",
		"headRefOid,statusCheckRollup,reviews")
	if !ok {
		return nil, waitReadFailed()
	}
	detail, err := decodeWaitDetail(raw, live)
	if err != nil {
		return nil, err
	}

	var threads []any
	if until == untilReviewChanged {
		var ref *core.RefusalError
		threads, ref = waitThreads(ctx, req)
		if ref != nil {
			return nil, ref
		}
	}

	return waitSnapshot(live, detail.Checks, detail.Reviews, threads)
}

func waitSnapshot(live map[string]any, checks []map[string]any, reviews, threads []any) (*WaitSnapshot, error) {
	head, ok := live["head"].(map[string]any)
	if !ok {
		return nil, incompleteRead()
	}
	if threads == nil {
		threads = []any{}
	}
	snapshot := &WaitSnapshot{
		State: strings.ToUpper(jq.StrOf(live["state"])), Head: jq.StrOf(head["sha"]),
		Reviews: jq.Compact(reviews), Threads: jq.Compact(threads), Checks: jq.Compact(checks),
	}
	if live["merged_at"] != nil {
		snapshot.State = waitMerged
	}
	snapshot.ChecksKnown, snapshot.ChecksDone, snapshot.ChecksGreen = waitChecks(checks)
	if !validWaitState(snapshot) {
		return nil, incompleteRead()
	}
	return snapshot, nil
}

func validWaitState(snapshot *WaitSnapshot) bool {
	return snapshot.Head != "" && (snapshot.State == stateOpen || snapshot.State == stateClosed || snapshot.State == waitMerged)
}

func (p *WaitProbe) pull(ctx context.Context, req *core.ReadRequest) (map[string]any, *core.RefusalError) {
	argv := []string{"api", "repos/" + req.Repo + "/pulls/" + req.Pr, "--include"}
	if p.etag != "" {
		argv = append(argv, "-H", "If-None-Match: "+p.etag)
	}
	if req.Commander == nil {
		return nil, waitReadFailed()
	}
	result, err := req.Commander.Run(ctx, &core.Command{Argv: append([]string{"gh"}, argv...)})
	if err != nil || result.StdoutTruncated {
		return nil, waitReadFailed()
	}
	raw := result.Stdout
	head, _ := curlauth.FinalResponse(raw)
	if result.ExitCode != 0 && httpStatusCode(strings.SplitN(head, "\n", 2)[0]) != "304" {
		return nil, waitReadFailed()
	}

	return p.parsePull(raw)
}

func httpStatusCode(statusLine string) string {
	fields := strings.Fields(statusLine)
	if len(fields) < 2 || !strings.HasPrefix(fields[0], "HTTP/") {
		return ""
	}
	return fields[1]
}

// parsePull reads the last answer in one `--include` document, so an interim or
// tunnel answer in front of it never stands for the host's.
func (p *WaitProbe) parsePull(raw string) (map[string]any, *core.RefusalError) {
	head, body := curlauth.FinalResponse(raw)
	reader := bufio.NewReader(strings.NewReader(head + "\n\n"))
	status, err := reader.ReadString('\n')
	if err != nil {
		return nil, waitReadFailed()
	}
	header, err := textproto.NewReader(reader).ReadMIMEHeader()
	if err != nil {
		return nil, waitReadFailed()
	}
	code := httpStatusCode(status)
	if code == "304" && p.cached != nil {
		return p.cached, nil
	}
	if code != "200" {
		return nil, waitReadFailed()
	}
	var doc map[string]any
	if json.NewDecoder(strings.NewReader(body)).Decode(&doc) != nil {
		return nil, waitReadFailed()
	}
	p.etag = http.Header(header).Get("ETag")
	p.cached = doc
	return doc, nil
}

func waitReadFailed() *core.RefusalError {
	return &core.RefusalError{Code: waitReadCode, Message: "could not read complete PR wait state"}
}

func waitChecks(checks []map[string]any) (bool, bool, bool) {
	return tallyChecks(checks, waitCheck)
}

// tallyChecks folds one host's check classifier over its rollup: every check
// must be readable, an empty rollup stays pending, and done/green need all.
func tallyChecks(checks []map[string]any, classify func(map[string]any) (bool, bool, bool)) (bool, bool, bool) {
	if len(checks) == 0 {
		return false, false, false
	}
	done, green := true, true
	for _, check := range checks {
		terminal, passed, known := classify(check)
		if !known {
			return false, false, false
		}
		done = done && terminal
		green = green && passed
	}
	return true, done, done && green
}

func waitCheck(check map[string]any) (bool, bool, bool) {
	switch jq.StrOf(check["__typename"]) {
	case "CheckRun":
		return waitCheckRun(check)
	case "StatusContext":
		return waitStatus(check)
	}
	return false, false, false
}

func waitCheckRun(check map[string]any) (bool, bool, bool) {
	switch jq.StrOf(check["status"]) {
	case "QUEUED", "IN_PROGRESS", "WAITING", "PENDING", "REQUESTED":
		return false, false, true
	case "COMPLETED":
		conclusion := jq.StrOf(check["conclusion"])
		if conclusion == "" {
			return false, false, false
		}
		return true, conclusion == "SUCCESS" || conclusion == "NEUTRAL" || conclusion == "SKIPPED", true
	}
	return false, false, false
}

func waitStatus(check map[string]any) (bool, bool, bool) {
	switch jq.StrOf(check["state"]) {
	case "PENDING", "EXPECTED":
		return false, false, true
	case "SUCCESS":
		return true, true, true
	case "ERROR", "FAILURE":
		return true, false, true
	}
	return false, false, false
}

type waitDetail struct {
	Head    string           `json:"headRefOid"`
	Checks  []map[string]any `json:"statusCheckRollup"`
	Reviews []any            `json:"reviews"`
}

func decodeWaitDetail(raw string, live map[string]any) (*waitDetail, error) {
	detail := &waitDetail{}
	if json.Unmarshal([]byte(raw), detail) != nil {
		return nil, incompleteRead()
	}
	if detail.Reviews == nil || len(detail.Reviews) >= waitPageLimit || len(detail.Checks) >= waitPageLimit {
		return nil, waitReadFailed()
	}
	head, ok := live["head"].(map[string]any)
	if !ok || detail.Head != jq.StrOf(head["sha"]) {
		return nil, incompleteRead()
	}
	return detail, nil
}
