package main

import (
	"context"
	"strings"

	"github.com/stainless-code/verdict/internal/adopt"
	backtestverb "github.com/stainless-code/verdict/internal/backtest"
	"github.com/stainless-code/verdict/internal/calibrate"
	"github.com/stainless-code/verdict/internal/checktree"
	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/configcmd"
	demo "github.com/stainless-code/verdict/internal/demo"
	"github.com/stainless-code/verdict/internal/doctor"
	drainverb "github.com/stainless-code/verdict/internal/drain"
	"github.com/stainless-code/verdict/internal/extension"
	"github.com/stainless-code/verdict/internal/fetch"
	"github.com/stainless-code/verdict/internal/fix"
	"github.com/stainless-code/verdict/internal/gate"
	handoffverb "github.com/stainless-code/verdict/internal/handoff"
	"github.com/stainless-code/verdict/internal/index"
	"github.com/stainless-code/verdict/internal/ingest"
	journalverb "github.com/stainless-code/verdict/internal/journal"
	"github.com/stainless-code/verdict/internal/learn"
	"github.com/stainless-code/verdict/internal/loop"
	"github.com/stainless-code/verdict/internal/pack"
	"github.com/stainless-code/verdict/internal/panel"
	"github.com/stainless-code/verdict/internal/prwait"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/ready"
	"github.com/stainless-code/verdict/internal/record"
	"github.com/stainless-code/verdict/internal/report"
	"github.com/stainless-code/verdict/internal/risk"
	runverb "github.com/stainless-code/verdict/internal/run"
	"github.com/stainless-code/verdict/internal/scaffold"
	"github.com/stainless-code/verdict/internal/threads"
	"github.com/stainless-code/verdict/internal/trend"
	"github.com/stainless-code/verdict/internal/triage"
	"github.com/stainless-code/verdict/internal/verify"
)

type arity uint8

const (
	arityPair arity = iota
	arityRepo
	arityOptional
	arityBare
)

type verbSpec struct {
	Run   readHandler
	Name  string
	Arity arity
}

var verbTable = []verbSpec{
	{Name: "demo", Arity: arityOptional, Run: demo.Run},
	{Name: "fetch", Arity: arityPair, Run: fetch.Run},
	{Name: cmdFetchLocal, Arity: arityPair, Run: fetch.RunLocal},
	{Name: "run", Arity: arityPair, Run: runverb.Run},
	{Name: "loop", Arity: arityRepo, Run: loop.Run},
	{Name: "panel", Arity: arityPair, Run: panel.Run},
	{Name: "record", Arity: arityPair, Run: record.Run},
	{Name: "adopt", Arity: arityPair, Run: adopt.Run},
	{Name: "ingest", Arity: arityPair, Run: ingest.Run},
	{Name: "fix", Arity: arityPair, Run: fix.Run},
	{Name: "post", Arity: arityPair, Run: record.RunPost},
	{Name: "triage", Arity: arityPair, Run: triage.Run},
	{Name: "report", Arity: arityPair, Run: report.Run},
	{Name: "next", Arity: arityPair, Run: report.RunNext},
	{Name: cmdShow, Arity: arityPair, Run: report.RunShow},
	{Name: "check-tree", Arity: arityBare, Run: checktree.Run},
	{Name: "verify", Arity: arityPair, Run: verify.Run},
	{Name: verbDoctor, Arity: arityBare, Run: doctor.Run},
	{Name: "calibrate", Arity: arityPair, Run: calibrate.Run},
	{Name: cmdReady, Arity: arityPair, Run: ready.Run},
	{Name: cmdPRWait, Arity: arityPair, Run: prwait.Run},
	{Name: "gate", Arity: arityPair, Run: gate.Run},
	{Name: cmdThreads, Arity: arityPair, Run: threads.Run},
	{Name: "trend", Arity: arityRepo, Run: trend.Run},
	{Name: "risk", Arity: arityRepo, Run: risk.Run},
	{Name: "handoff", Arity: arityPair, Run: handoffverb.Run},
	{Name: "index", Arity: arityBare, Run: index.Run},
	{Name: "journal", Arity: arityPair, Run: journalverb.Run},
	{Name: "backtest", Arity: arityOptional, Run: backtestverb.Run},
	{Name: "learn", Arity: arityBare, Run: learn.Run},
	{Name: "pack", Arity: arityBare, Run: pack.Run},
	{Name: "extension", Arity: arityBare, Run: extension.Run},
	{Name: "init", Arity: arityBare, Run: scaffold.Run},
	{Name: verbSkill, Arity: arityBare, Run: runSkillVerb},
	{Name: "upgrade", Arity: arityBare, Run: nil},
	{Name: "uninstall", Arity: arityBare, Run: nil},
	{Name: verbMCP, Arity: arityBare, Run: nil},
	{Name: "serve", Arity: arityBare, Run: nil},
	{Name: verbDashboard, Arity: arityOptional, Run: nil},
	{Name: "config", Arity: arityPair, Run: configcmd.Run},
	{Name: cmdDrain, Arity: arityPair, Run: drainverb.Run},
	{Name: verbACP, Arity: arityBare, Run: nil},
	{Name: verbLSP, Arity: arityBare, Run: nil},
}

var verbIndex = indexVerbs(verbTable)

var verbsHint = strings.Join(verbNames(), "|")

var bareVerbs = verbsWith(arityBare)

func indexVerbs(table []verbSpec) map[string]*verbSpec {
	byName := make(map[string]*verbSpec, len(table))
	for i := range table {
		byName[table[i].Name] = &table[i]
	}
	return byName
}

func verbNames() []string {
	names := make([]string, len(verbTable))
	for i := range verbTable {
		names[i] = verbTable[i].Name
	}
	return names
}

func verbsWith(want arity) map[string]bool {
	set := make(map[string]bool)
	for i := range verbTable {
		if verbTable[i].Arity == want {
			set[verbTable[i].Name] = true
		}
	}
	return set
}

func arityOf(cmd string) arity {
	if spec, ok := verbIndex[cmd]; ok {
		return spec.Arity
	}
	return arityPair
}

func runSkillVerb(ctx context.Context, r *cli.Runner, rest []string, req readcommon.Request) int {
	return runSkill(ctx, r, rest, req.Env, req.RootPath())
}
