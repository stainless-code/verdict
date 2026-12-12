package run

import (
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/agentcatalog"
)

func TestScrubSecrets(t *testing.T) {
	t.Parallel()
	environ := []string{"GH_TOKEN=ghp_examplevalue", "PATH=/usr/bin"}
	got := scrubSecrets("auth with ghp_examplevalue failed at /usr/bin/gh", environ, nil)
	if strings.Contains(got, "ghp_examplevalue") {
		t.Fatalf("scrubSecrets kept the environment secret: %q", got)
	}
	if !strings.Contains(got, "/usr/bin/gh") {
		t.Errorf("scrubSecrets dropped non-secret text: %q", got)
	}
	got = scrubSecrets("arg[2]=sk-repro-secret-123\nexit=0", nil, []string{"sk-repro-secret-123"})
	if strings.Contains(got, "sk-repro-secret-123") {
		t.Fatalf("scrubSecrets kept the argument secret: %q", got)
	}
	if got != "arg[2]="+redactedValue+"\nexit=0" {
		t.Errorf("scrubSecrets = %q, want only the credential replaced", got)
	}
}

func TestScrubSecretsKeepsItsPolicy(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		text    string
		want    string
		environ []string
		args    []string
	}{
		{
			name: "argument-secret-below-the-environment-floor",
			text: "arg[3]=short",
			args: []string{"short"},
			want: "arg[3]=" + redactedValue,
		},
		{
			name:    "environment-and-argument-overlap",
			text:    "token=secretvalueEXTRA",
			environ: []string{"API_KEY=secretvalue"},
			args:    []string{"valueEXTRA"},
			want:    "token=" + redactedValue,
		},
		{
			name: "empty-argument-value",
			text: "exit=0",
			args: []string{""},
			want: "exit=0",
		},
		{
			name:    "non-secret-variable-untouched",
			text:    "path=/usr/bin/gh",
			environ: []string{"PATH=/usr/bin/gh"},
			want:    "path=/usr/bin/gh",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := scrubSecrets(tc.text, tc.environ, tc.args); got != tc.want {
				t.Errorf("scrubSecrets(%q) = %q, want %q", tc.text, got, tc.want)
			}
		})
	}
}

func TestDirectiveNamesTheArtifact(t *testing.T) {
	t.Parallel()
	pr := directive("acme/app", "42", ".verdict/state/42", ".verdict/state/42/review.json", false, false,
		builtinPlan(t))
	for _, want := range []string{
		"acme/app PR 42", ".verdict/state/42", "review.json", "PR.json",
		"schema_version", "does not read your prose",
	} {
		if !strings.Contains(strings.ToLower(pr), strings.ToLower(want)) {
			t.Errorf("directive does not name %q:\n%s", want, pr)
		}
	}
	local := directive("acme/app", "local-work", ".verdict/state/local-work",
		".verdict/state/local-work/review.json", true, false, builtinPlan(t))
	if !strings.Contains(local, "source.json") || strings.Contains(local, "PR.json") {
		t.Errorf("local directive names the wrong metadata file:\n%s", local)
	}
	if !strings.Contains(local, "local change local-work") {
		t.Errorf("local directive misnames the subject:\n%s", local)
	}
}

const pipelineDirective = "Review acme/app PR 42 and write exactly one review file.\n\n" +
	"Read `.verdict/state/42/procedure.md` first; it is the authoritative Procedure for this review " +
	"(an installed skill may be older). Then the bundle at .verdict/state/42: PR.json, " +
	"roles.txt, and toc.txt indexing full.diff, plus kb.txt, sensitive.txt, and panel when the run " +
	"carries them.\n\n" +
	"Write .verdict/state/42/review.json FIRST with {\"schema_version\": \"1\", \"findings\": []}, then " +
	"update that same file with {\"schema_version\": \"1\", \"findings\": [{\"path\": ..., \"line\": 2, " +
	"\"severity\": ..., \"claim\": ..., \"quote\": ..., \"confidence\": ...}], \"spec_checks\": [], " +
	"\"receipts\": [], \"coverage\": [], \"summary\": ...} (optional \"resolved\" and \"triage\"). Write nothing else in the bundle.\n\n" +
	"verdict launched this one process and validates that file; it does not read your prose, retry " +
	"you, or post. Do not post, merge, or push: publishing is an explicit verdict post.\n\n" +
	"The review pipeline is recipe default@1.0.0 (builtin): lenses none; synthesize; dedupe; rank. " +
	"These are declarations, not selections: verdict launched this one process and never chose a model.\n"

func TestDirectiveIsByteExact(t *testing.T) {
	t.Parallel()
	got := directive("acme/app", "42", ".verdict/state/42", ".verdict/state/42/review.json", false, false,
		builtinPlan(t))
	if got != pipelineDirective {
		t.Fatalf("directive =\n%q\nwant\n%q", got, pipelineDirective)
	}
}

func TestDirectiveKeepsAPercentPathLiteral(t *testing.T) {
	t.Parallel()
	bundle := "/checkouts/%s/%d/100%%/42"
	artifact := bundle + "/review.json"
	plan := builtinPlan(t)

	whole := directive("acme/app", "42", bundle, artifact, false, false, plan)
	if want := "Then the bundle at " + bundle + ": PR.json"; !strings.Contains(whole, want) {
		t.Errorf("directive does not keep the path literally, want %q in:\n%s", want, whole)
	}
	if want := "Write " + artifact + " FIRST with {\"schema_version\": \"1\", \"findings\": []}"; !strings.Contains(whole, want) {
		t.Errorf("directive mangles the write instruction, want %q in:\n%s", want, whole)
	}
	if strings.Contains(whole, "%!") {
		t.Errorf("directive rendered a format operand as data:\n%s", whole)
	}
}

func TestStageDirectivesKeepThePercentPathLiteral(t *testing.T) {
	t.Parallel()
	bundle := "/checkouts/%s/%d/100%%/42"
	artifact := bundle + "/review.json"
	plan := builtinPlan(t)

	first := staged{index: 1, stage: plan.Stages[0]}
	stageOne := stageDirective("acme/app", "42", bundle, artifact, false, false, plan, &first)
	if want := "Write " + artifact + " FIRST with {\"schema_version\": \"1\", \"findings\": []}"; !strings.Contains(stageOne, want) {
		t.Errorf("stage 1 lost its first-write instruction, want %q in:\n%s", want, stageOne)
	}

	at := staged{index: 2, stage: plan.Stages[1]}
	stage := stageDirective("acme/app", "42", bundle, artifact, false, false, plan, &at)
	if want := "Read " + artifact + ", the review the previous stage wrote."; !strings.Contains(stage, want) {
		t.Errorf("stage directive does not keep the path literally, want %q in:\n%s", want, stage)
	}
	want := "Update " + artifact + " in place: never reset it to the empty document; keep " +
		"every earlier finding and value unless this stage's task says to merge, drop or reorder it"
	if !strings.Contains(stage, want) {
		t.Errorf("stage 2 mangles the update instruction, want %q in:\n%s", want, stage)
	}
	if !strings.Contains(stage, "never reset it to the empty document") {
		t.Errorf("stage 2 lost the never-reset guard:\n%s", stage)
	}
	if strings.Contains(stage, "FIRST with") {
		t.Errorf("stage 2 still tells the agent to overwrite the earlier review:\n%s", stage)
	}
	if strings.Contains(stage, "%!") {
		t.Errorf("stage directive rendered a format operand as data:\n%s", stage)
	}
}

func assertAgentTableFields(t *testing.T, table []string) {
	t.Helper()
	noModel := map[string]bool{"bob": true, "forge": true, "jazz": true, "rovodev": true, "zcode": true}
	for _, name := range table {
		def, ok := lookupAgent(name)
		if !ok || def.Binary == "" || def.Install == "" {
			t.Errorf("agent %q has no binary or install hint: %+v", name, def)
		}
		if def.ModelFlag == "" && !noModel[name] {
			t.Errorf("agent %q has no model flag: %+v", name, def)
		}
	}
}

func TestAgentTableIsSortedAndUnique(t *testing.T) {
	t.Parallel()
	table := tableNames()
	if !slices.IsSorted(table) {
		t.Errorf("agent table is not sorted: %v", table)
	}
	if len(slices.Compact(slices.Clone(table))) != len(table) {
		t.Errorf("agent table repeats a name: %v", table)
	}
	assertKnownNamesEnumerateTable(t, table)
	assertAgentTableFields(t, table)
	if _, ok := lookupAgent("gpt"); ok {
		t.Error("lookupAgent resolved an agent that is not in the table")
	}
}

func tableNames() []string {
	names := make([]string, 0, len(AgentNames()))
	for _, row := range agentcatalog.All() {
		if row.Launch != nil {
			names = append(names, row.Name)
		}
	}
	return names
}

func assertKnownNamesEnumerateTable(t *testing.T, table []string) {
	t.Helper()
	known := AgentNames()
	slices.Sort(known)
	if !slices.Equal(known, table) {
		t.Errorf("known names %v do not enumerate the table %v", known, table)
	}
}
