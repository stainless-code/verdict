package loopcore

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"

	"github.com/stainless-code/verdict/internal/core"
	fetchcore "github.com/stainless-code/verdict/internal/core/fetch"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
	"github.com/stainless-code/verdict/internal/core/reviewflow"
	runcore "github.com/stainless-code/verdict/internal/core/run"
	verifycore "github.com/stainless-code/verdict/internal/core/verify"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/spend"
)

const (
	costFile = "cost.json"
	zeroUSD  = "0"
)

type phases interface {
	fetch(ctx context.Context, name string) ([]string, *core.RefusalError)
	authorize(ctx context.Context, b *reviewflow.Bundle, launch reviewflow.Launch, dir, launchID string) ([]string, *core.RefusalError)
	review(ctx context.Context, b *reviewflow.Bundle, launch reviewflow.Launch, dir, launchPrefix string) ([]string, *core.RefusalError)
	record(ctx context.Context, b *reviewflow.Bundle) (*core.RecordData, []string, *core.RefusalError)
	gate(ctx context.Context, b *reviewflow.Bundle) (bool, []string, *core.RefusalError)
	fix(ctx context.Context, b *reviewflow.Bundle, launch reviewflow.Launch, directive, dir, launchID string) *core.RefusalError
	declared(dir string) bool
	verify(ctx context.Context, b *reviewflow.Bundle, timeout string) (*Verify, []string)
	cost(dir string) spend.MTD
}

type flowPhases struct {
	req       *Request
	runVerify func(context.Context, *verifycore.Request) (*verifycore.Response, *core.RefusalError)
	noUsage   bool
}

func (p *flowPhases) fetch(ctx context.Context, name string) ([]string, *core.RefusalError) {
	b := &reviewflow.Bundle{Dir: p.req.RepoRoot, Repo: p.req.Repo, Pr: name}
	resp, ref := p.req.Flow.FetchLocal(ctx, b, &fetchcore.LocalFlags{}, nil)
	if ref != nil {
		return nil, ref
	}
	return resp.Warnings, nil
}

func (p *flowPhases) authorize(
	ctx context.Context, b *reviewflow.Bundle, launch reviewflow.Launch, dir, launchID string,
) ([]string, *core.RefusalError) {
	req := p.req.Flow.RunRequest(b, launch, nil)
	req.PassThrough = p.req.fixArgs()
	return runcore.AuthorizeSpawn(ctx, req, dir, launchID, runcore.SpawnModel(req, p.req.Flow.Agents))
}

func (p *flowPhases) measuring(req *core.RunRequest) {
	req.MeasureSpend = !p.noUsage
	req.OnUsageRejected = func() { p.noUsage = true }
}

func (p *flowPhases) review(
	ctx context.Context, b *reviewflow.Bundle, launch reviewflow.Launch, dir, launchPrefix string,
) ([]string, *core.RefusalError) {
	req := p.req.Flow.RunRequest(b, launch, nil)
	req.PassThrough = p.req.AgentArgs
	req.AllowUnsandboxedReview, req.UnsandboxedOptOut = p.req.AllowUnsandboxedReview, true
	req.AllowAgentTooling = p.req.AllowAgentTooling
	req.AllowAgentShell = p.req.AllowAgentShell
	p.measuring(req)
	model := runcore.SpawnModel(req, p.req.Flow.Agents)
	var attempts []*attemptCost
	var warnings []string
	req.OnSpend = func(attempt int, usd, pricedBy string) {
		if attempt >= 1 && attempt <= len(attempts) {
			attempts[attempt-1].measured = &spawnPrice{usd: usd, by: pricedBy}
		}
	}
	req.Admit = func(ctx context.Context, attempt int) *core.RefusalError {
		captureLast(dir, attempts)
		id := launchPrefix + "-" + strconv.Itoa(attempt)
		prior := snapshotCost(dir)
		w, ref := runcore.AuthorizeSpawn(ctx, req, dir, id, model)
		warnings = append(warnings, w...)
		if ref == nil {
			attempts = append(attempts, &attemptCost{id: id, prior: prior})
		}
		return ref
	}
	ran, ref := runcore.WithAgents(ctx, req, p.req.Flow.Agents)
	captureLast(dir, attempts)
	p.priceReview(ctx, req, dir, attempts, model)
	if ref != nil {
		return warnings, ref
	}
	return append(warnings, ran.Warnings...), nil
}

type attemptCost struct {
	measured *spawnPrice
	prior    *costSnapshot
	id       string
	record   []byte
}

type costSnapshot struct {
	info os.FileInfo
	body []byte
}

func snapshotCost(dir string) *costSnapshot {
	info, err := os.Lstat(filepath.Join(dir, costFile))
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	return &costSnapshot{info: info, body: spend.ReadBundleFile(dir, costFile)}
}

func (s *costSnapshot) same(o *costSnapshot) bool {
	return s != nil && o != nil && os.SameFile(s.info, o.info) && s.info.ModTime().Equal(o.info.ModTime()) &&
		s.info.Size() == o.info.Size() && bytes.Equal(s.body, o.body)
}

type spawnPrice struct {
	usd string
	by  string
}

func captureLast(dir string, attempts []*attemptCost) {
	if len(attempts) == 0 {
		return
	}
	last := attempts[len(attempts)-1]
	now := snapshotCost(dir)
	if now == nil || last.prior.same(now) {
		return
	}
	last.record = now.body
}

func (p *flowPhases) priceReview(
	ctx context.Context, req *core.RunRequest, dir string, attempts []*attemptCost, model string,
) {
	for _, a := range attempts {
		if price, ok := p.attemptPrice(a, model); ok {
			p.price(ctx, req, dir, a.id, price)
		}
	}
}

func (p *flowPhases) attemptPrice(a *attemptCost, model string) (spawnPrice, bool) {
	if a.measured != nil {
		return *a.measured, true
	}
	if usd, ok := recordAmount(a.record); ok {
		return spawnPrice{usd: usd, by: spend.PricedAgent}, true
	}
	return p.projected(model)
}

func (p *flowPhases) projected(model string) (spawnPrice, bool) {
	usd, ok := spend.MedianMeasured(readcommon.StateDir(p.req.RepoRoot), p.req.Agent, model)
	return spawnPrice{usd: usd, by: spend.PricedProjected}, ok
}

func recordAmount(record []byte) (string, bool) {
	doc, ok := decodeReport(record)
	if !ok {
		return "", false
	}
	obj, ok := doc.(*jq.Obj)
	if !ok {
		return "", false
	}
	return knownAmount(obj)
}

func (p *flowPhases) price(ctx context.Context, req *core.RunRequest, dir, id string, price spawnPrice) {
	if ref := runcore.PriceSpawn(ctx, req, dir, id, price.usd, price.by); ref != nil {
		p.req.Flow.Warn("could not price spawn " + id + ": " + ref.Message)
	}
}

func (p *flowPhases) record(
	ctx context.Context, b *reviewflow.Bundle,
) (*core.RecordData, []string, *core.RefusalError) {
	recorded, ref := p.req.Flow.Record(ctx, b, reviewflow.RecordOptions{RequireCoverage: true}, nil)
	if ref != nil {
		return nil, nil, ref
	}
	return recorded.Data, recorded.Warnings, nil
}

func (p *flowPhases) gate(ctx context.Context, b *reviewflow.Bundle) (bool, []string, *core.RefusalError) {
	resp, ref := reportcore.Run(ctx, &reportcore.Request{
		ReadRequest: p.req.Flow.Read(b),
		Flags:       reportcore.Flags{Check: p.req.MaxSeverity, Coverage: gateCoverage, Live: gateLive},
		Effective:   p.req.Flow.Effective,
	})
	if ref != nil {
		return false, nil, ref
	}
	return !resp.GateFailed, resp.Warnings, nil
}

func (p *flowPhases) fix(
	ctx context.Context, b *reviewflow.Bundle, launch reviewflow.Launch, directive, dir, launchID string,
) *core.RefusalError {
	if ref := readcommon.RefuseUnsafeArtifacts(p.req.RepoRoot, dir, patchFile, fixCostFile); ref != nil {
		return ref
	}
	req := p.req.Flow.RunRequest(b, launch, nil)
	req.PassThrough = p.req.fixArgs()
	p.measuring(req)
	out, ref := runcore.Dispatch(ctx, req, p.req.Flow.Agents, directive)
	if price, ok := p.fixPrice(out, dir, runcore.SpawnModel(req, p.req.Flow.Agents)); ok {
		p.price(ctx, req, dir, launchID, price)
	}
	return ref
}

func (p *flowPhases) fixPrice(out runcore.Dispatched, dir, model string) (spawnPrice, bool) {
	switch {
	case out.USD != "":
		return spawnPrice{usd: out.USD, by: out.PricedBy}, true
	case !out.Ran:
		return spawnPrice{usd: zeroUSD, by: spend.PricedNotStarted}, true
	}
	if usd, ok := reportedSpend(dir); ok {
		return spawnPrice{usd: usd, by: spend.PricedAgent}, true
	}
	return p.projected(model)
}

func reportedSpend(dir string) (string, bool) {
	doc, ok := decodeReport(spend.ReadBundleFile(dir, fixCostFile))
	if !ok {
		return "", false
	}
	obj, ok := doc.(*jq.Obj)
	if !ok {
		return "", false
	}
	return knownAmount(obj)
}

func decodeReport(raw []byte) (any, bool) {
	if raw == nil {
		return nil, false
	}
	doc, err := jq.DecodeOrdered(raw)
	return doc, err == nil
}

func knownAmount(obj *jq.Obj) (string, bool) {
	est, _ := obj.Get("est_usd")
	var lit string
	switch num := est.(type) {
	case json.Number:
		lit = num.String()
	case jq.Number:
		lit = num.String()
	default:
		return "", false
	}
	if lit == "" || !spend.ValidLimit(lit) {
		return "", false
	}
	return lit, true
}

func (p *flowPhases) declared(dir string) bool {
	return readcommon.IsRegularNoFollow(filepath.Join(dir, patchFile))
}

func (p *flowPhases) verify(ctx context.Context, b *reviewflow.Bundle, timeout string) (*Verify, []string) {
	read := p.req.Flow.Read(b)
	read.Runtime = &core.Runtime{
		Env: read.Env, Now: read.Now, Progress: read.Progress, Commander: p.req.Flow.AgentCommander,
	}
	sandbox, networkOnly := verifyPosture(p.req)
	run := p.runVerify
	if run == nil {
		run = verifycore.Run
	}
	resp, ref := run(ctx, &verifycore.Request{
		ReadRequest:        read,
		TimeoutRaw:         timeout,
		Environ:            p.req.Flow.Environ,
		JSONMode:           p.req.Flow.JSONMode,
		Sandbox:            sandbox,
		SandboxNetworkOnly: networkOnly,
	})
	if ref != nil {
		return &Verify{Refusal: asRefusal(ref)}, ref.Warnings
	}
	exit := resp.Exit
	return &Verify{Exit: &exit, TimedOut: resp.TimedOut}, resp.Warnings
}

func verifyPosture(req *Request) (sandbox, networkOnly bool) {
	return !req.VerifyNoSandbox && !req.VerifySandboxNetworkOnly, req.VerifySandboxNetworkOnly
}

func (p *flowPhases) cost(dir string) spend.MTD {
	return spend.BundleTotal(dir)
}
