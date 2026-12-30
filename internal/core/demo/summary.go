package democore

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/approval"
	fetchcore "github.com/stainless-code/verdict/internal/core/fetch"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/diagram"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/overrides"
	"github.com/stainless-code/verdict/internal/shellquote"
)

const (
	fetchedViaGh        = "gh"
	fetchedViaPublicAPI = "public-api"
)

const keptMessage = "demo bundle kept at "

const (
	modeRemote = "remote"
	modeLocal  = "local"
)

const nextStep = "verdict init --ci github"

const (
	shortSHALen    = 7
	milliPerSecond = 1000
	numberBits     = 64
	space          = " "
	decimalBase    = 10
)

// Data is the demo envelope's `data` object. Field order is the published
// order.
type Data struct { //nolint:govet // field order is the published property order
	Mode       string       `json:"mode"`
	URL        string       `json:"url,omitempty"`
	FetchedVia string       `json:"fetched_via"`
	HeadSHA    string       `json:"head_sha"`
	BaseSHA    string       `json:"base_sha"`
	Agent      AgentData    `json:"agent"`
	Finders    int          `json:"finders"`
	ReviewBody string       `json:"review_body"`
	Topology   string       `json:"topology"`
	Findings   FindingsData `json:"findings"`
	Approval   any          `json:"approval"`
	BundleDir  string       `json:"bundle_dir"`
	Kept       bool         `json:"kept"`
	DurationMS int64        `json:"duration_ms"`
}

// AgentData names the agent the demo launched.
type AgentData struct {
	Name   string `json:"name"`
	Binary string `json:"binary"`
}

// FindingsData is the merge's own count summary.
type FindingsData struct {
	Kept  int `json:"kept"`
	Moved int `json:"moved"`
	Open  int `json:"open"`
}

type outcome struct {
	fetched *fetchcore.Response
	ran     *core.RunResponse
	record  *recordcore.Response
}

func fillResponse(resp *Response, req *Request, b *bundle, out outcome, started time.Time) {
	block := topologyBlock(req, out.record.Data.Dir, b.pr)
	resp.Body = out.record.Body
	resp.Header = header(b)
	resp.Steps = Steps(b, out)
	resp.Next = nextStep
	resp.Topology = block
	resp.TopologyAppended = topologyAppended(req, out.record.Data.Dir, b.pr)
	resp.Data = &Data{
		Mode:       mode(b),
		URL:        req.Target,
		FetchedVia: b.fetchedVia,
		HeadSHA:    headSHA(out),
		BaseSHA:    baseSHA(out),
		Agent:      agentData(out),
		Finders:    1,
		ReviewBody: out.record.Body,
		Topology:   block,
		Findings: FindingsData{
			Kept:  out.record.Data.Anchors.Kept,
			Moved: out.record.Data.Anchors.Moved,
			Open:  out.record.Data.Findings.Open,
		},
		Approval:   core.Wire(out.record.Data.Approval),
		BundleDir:  b.dir,
		Kept:       req.Keep,
		DurationMS: elapsed(req, started),
	}
	resp.Facts = summaryLine(resp, out)
	resp.Warnings = dedupe(resp.Warnings)
}

func elapsed(req *Request, started time.Time) int64 {
	ms := nowOf(req).Sub(started).Milliseconds()
	if ms < 0 {
		return 0
	}
	return ms
}

func headSHA(out outcome) string {
	if out.fetched == nil || out.fetched.Data == nil {
		return ""
	}
	return out.fetched.Data.HeadSHA
}

func baseSHA(out outcome) string {
	if out.fetched == nil || out.fetched.Data == nil {
		return ""
	}
	return out.fetched.Data.BaseSHA
}

func agentData(out outcome) AgentData {
	if out.ran == nil || out.ran.Data == nil {
		return AgentData{}
	}
	return AgentData{Name: out.ran.Data.Agent, Binary: out.ran.Data.Binary}
}

func mode(b *bundle) string {
	if b.checkout != "" {
		return modeLocal
	}
	return modeRemote
}

func topologyBlock(req *Request, bundleDir, pr string) string {
	if !req.Effective.StructuralTopology() {
		return ""
	}
	return diagram.Block(diagram.LoadBundle(bundleDir), pr)
}

func topologyAppended(req *Request, bundleDir, pr string) bool {
	if topologyBlock(req, bundleDir, pr) == "" {
		return false
	}
	set := overrides.At(filepath.Join(bundleDir, controls.DirName, "overrides"))
	return !diagram.Large(diagram.LoadBundle(bundleDir), set)
}

func header(b *bundle) string {
	via := "read with gh"
	switch b.fetchedVia {
	case fetchedViaPublicAPI:
		via = "read via the public GitHub API (no gh login)"
	case fetchedViaGit:
		via = "local review of your working tree"
		if b.rangeSpec != "" {
			via = "local review of " + b.rangeSpec
		}
	}
	return fmt.Sprintf("verdict %s · %s#%s · %s", verbName, b.repo, b.pr, via)
}

func summaryLine(resp *Response, out outcome) string {
	parts := []string{changeSize(out), commitRange(out)}
	parts = append(parts,
		"agent "+resp.Data.Agent.Name+" (finders "+strconv.Itoa(resp.Data.Finders)+")",
		duration(resp.Data.DurationMS))
	return strings.Join(parts, " · ")
}

func changeSize(out outcome) string {
	if out.fetched == nil || out.fetched.Data == nil {
		return "0 files"
	}
	d := out.fetched.Data
	return plural(count(d.Files), "file", "files") +
		" · +" + number(d.Additions) + " −" + number(d.Deletions)
}

func commitRange(out outcome) string {
	head, base := headSHA(out), baseSHA(out)
	if head == "" && base == "" {
		return "no commit"
	}
	return short(base) + " → " + short(head)
}

func short(sha string) string {
	if len(sha) > shortSHALen {
		return sha[:shortSHALen]
	}
	if sha == "" {
		return "unknown"
	}
	return sha
}

func count(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		return decimalCount(string(n))
	case jq.Number:
		return decimalCount(string(n))
	default:
		return 0
	}
}

func decimalCount(raw string) int {
	f, err := strconv.ParseFloat(raw, numberBits)
	if err != nil {
		return 0
	}
	return int(f)
}

func number(v any) string { return strconv.Itoa(count(v)) }

func plural(n int, one, many string) string {
	if n == 1 {
		return strconv.Itoa(n) + space + one
	}
	return strconv.Itoa(n) + space + many
}

func duration(ms int64) string {
	if ms < milliPerSecond {
		return strconv.FormatInt(ms, decimalBase) + "ms"
	}
	return strconv.FormatFloat(float64(ms)/milliPerSecond, 'f', 1, numberBits) + "s"
}

// Steps is the human "next" block.
func Steps(b *bundle, out outcome) []string {
	agent := agentData(out).Name
	if agent == "" {
		agent = "<agent>"
	}
	explicit := explicitRun(b, agent)
	other := "verdict demo                        # review your own uncommitted changes"
	if b.checkout != "" {
		other = "verdict demo " + publicURLShape
	}
	steps := []string{
		nextStep + "            # review every PR in your repo",
		other,
		explicit,
	}
	if b.fetchedVia == fetchedViaPublicAPI {
		steps = append(steps, "# the demo read the public API anonymously: run 'gh auth login' before the fetch step")
	}
	return steps
}

func explicitRun(b *bundle, agent string) string {
	repo := shellquote.Arg(b.repo)
	fetch, name := "verdict fetch "+repo, b.pr
	record := "verdict record " + repo + " " + name + " --dry-run"
	if b.checkout != "" {
		fetch, name = "verdict fetch-local "+repo, localName
		record = "verdict record " + repo + " " + name +
			" && verdict gate " + repo + " " + name + " --max-severity " + approval.DefaultApprovalTier
	}
	rangeFlag := ""
	if b.rangeSpec != "" {
		rangeFlag = " --range " + shellquote.Arg(b.rangeSpec)
	}
	return fmt.Sprintf("%s %s%s && verdict run %s %s --agent %s --finders 1%s && %s",
		fetch, name, rangeFlag, repo, name, shellquote.Arg(agent), b.optIns, record)
}

func optIns(req *Request) string {
	out := ""
	if req.AllowAgentTooling {
		out += " --allow-agent-tooling"
	}
	if req.AllowAgentShell {
		out += " --allow-agent-shell"
	}
	return out
}

func dedupe(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, line := range in {
		if line == "" || seen[line] {
			continue
		}
		seen[line] = true
		out = append(out, line)
	}
	return out
}
