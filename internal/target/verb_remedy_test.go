package target

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

// remedyVerbs are the verbs the front door resolves a target for, split by
// the arguments each accepts: the provider verbs, the pair verbs, and the
// repository-only verbs.
var (
	remedyProviderVerbs = []string{"fetch", "threads", "drain", "pr-wait"}
	remedyPairVerbs     = []string{
		"run", "panel", "record", "adopt", "ingest", "fix", "post", "triage",
		"report", "next", "show", "verify", "calibrate", "ready", "gate",
		"handoff", "journal", "config", "threads resolve",
	}
	remedyRepoVerbs = []string{"loop", "trend", "risk"}
)

// assertRemedyNamesOnlyOwnFlags proves one refusal and its hint, rendered
// for verb, mention `--provider` only when verb takes it and a pull request
// number only when verb takes one.
func assertRemedyNamesOnlyOwnFlags(t *testing.T, verb string, repoOnly bool, ref *core.RefusalError) {
	t.Helper()
	if ref == nil {
		t.Fatalf("verb %s: want a refusal", verb)
	}
	text := ref.Message + "\n" + core.VerbRefusalHint(verb, ref)
	assertProviderSpelling(t, verb, text)
	if repoOnly && strings.Contains(text, "<pr>") {
		t.Errorf("verb %s refusal offers a <pr> it does not take:\n%s", verb, text)
	}
}

func assertProviderSpelling(t *testing.T, verb, text string) {
	t.Helper()
	providerVerb := verb == "fetch" || verb == "threads" || verb == "drain" || verb == "pr-wait"
	switch {
	case !providerVerb && strings.Contains(text, "--provider"):
		t.Errorf("verb %s refusal names --provider it does not take:\n%s", verb, text)
	case providerVerb && !strings.Contains(text, "--provider"):
		t.Errorf("verb %s refusal lost the --provider it takes:\n%s", verb, text)
	}
}

// checkVerbRemedies proves the unknown-host URL refusal, the unknown-host
// origin refusal, and the host-mismatch refusal for one verb each name only
// flags and arguments that verb accepts, hints included.
func checkVerbRemedies(t *testing.T, verb string, repoOnly bool) {
	t.Helper()
	q := &Request{
		Verb: verb, RepoOnly: repoOnly, PrArg: "<pr>",
		Repo: "https://ghe.corp.example/a/b/pull/1",
	}
	assertRemedyNamesOnlyOwnFlags(t, verb, repoOnly, resolve(t, &fakeGit{}, Deps{}, q).Refusal)

	q = &Request{Verb: verb, RepoOnly: repoOnly, PrArg: "<pr>"}
	assertRemedyNamesOnlyOwnFlags(t, verb, repoOnly,
		resolve(t, &fakeGit{origin: "https://ghe.corp.example/acme/app.git"}, Deps{}, q).Refusal)

	q = &Request{Verb: verb, RepoOnly: repoOnly, PrArg: "<pr>", Repo: "12"}
	if repoOnly {
		q.Repo = ""
	}
	assertRemedyNamesOnlyOwnFlags(t, verb, repoOnly,
		resolve(t, &fakeGit{origin: "https://github.com:8443/acme/app.git"}, Deps{}, q).Refusal)
}

// TestRefusalsNameOnlyTheVerbsOwnFlags proves, per target-resolving verb,
// that its target refusals name only its own flags and arguments.
func TestRefusalsNameOnlyTheVerbsOwnFlags(t *testing.T) {
	for _, group := range []struct {
		verbs    []string
		repoOnly bool
	}{
		{verbs: remedyProviderVerbs},
		{verbs: remedyPairVerbs},
		{verbs: remedyRepoVerbs, repoOnly: true},
	} {
		for _, verb := range group.verbs {
			t.Run(verb, func(t *testing.T) { checkVerbRemedies(t, verb, group.repoOnly) })
		}
	}
}
