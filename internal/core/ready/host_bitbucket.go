package readycore

import (
	"context"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/bitbucket"
	"github.com/stainless-code/verdict/internal/core"
	postcore "github.com/stainless-code/verdict/internal/core/post"
	"github.com/stainless-code/verdict/internal/jq"
)

const providerBitbucket = "bitbucket"

// The Bitbucket vocabulary the live reads fold onto the canonical keys.
const (
	bitbucketGitCheck = "git_mergeability_check"
	// bitbucketStatusPage is the page a statuses read requests.
	bitbucketStatusPage = "/statuses?pagelen=100"
	// bitbucketMaxCommits bounds the commit reads one statuses list may cost.
	bitbucketMaxCommits = 10
	keyStatusKey        = "key"
	keyStatusState      = "state"
	keyUser             = "user"
	// The canonical keys every host's live read folds onto, shared by the tail.
	keyHeadRefOid = "headRefOid"
	keyIsDraft    = "isDraft"
	keyState      = keyStatusState
	keyMergeable  = "mergeable"
	keyMergeState = "mergeStateStatus"
	keyBody       = "body"
	keyNotes      = "notes"
	// bitbucketStateFailed is a status or a git check that did not pass.
	bitbucketStateFailed = "FAILED"
	// bitbucketStateStopped is a status that was stopped before it finished.
	bitbucketStateStopped = "STOPPED"
)

// bitbucketLive reads the live pull request and folds it onto the canonical
// keys the shared tail applies.
func bitbucketLive(ctx context.Context, st *state, dir string) *core.RefusalError {
	bb, _, stderr, ref := bitbucketReadPull(ctx, st)
	writeErrFile(st, dir+"/.ready.err", stderr)
	if ref != nil {
		return ref
	}
	if st.live["state"] == stateOpen {
		bitbucketMergeability(ctx, st, bb)
	}
	applyLive(st, dir)
	return nil
}

// bitbucketReadPull is the pull request read alone, with no bundle directory:
// `pr-wait` shares it and must write no local file. It returns the host's
// stderr for the caller that stages it.
func bitbucketReadPull(
	ctx context.Context, st *state,
) (*postcore.BitbucketPR, postcore.BitbucketPull, string, *core.RefusalError) {
	bb, ref := postcore.OpenBitbucket(st.commander(), st.env(), st.repo, st.pr)
	if ref != nil {
		return nil, postcore.BitbucketPull{}, "", st.withWarnings(ref)
	}
	pull, stderr, err := bb.Pull(ctx)
	if err != nil {
		return nil, pull, stderr, bitbucketReadRefusal(st, cmpFirst(stderr, err.Error()))
	}
	live, ok := bitbucketLiveMap(&pull)
	if !ok {
		return nil, pull, stderr, bitbucketReadRefusal(st, "the answer names no state or draft flag")
	}
	st.live = live
	if pull.Head == "" {
		st.warn("bitbucket abbreviates the PR head and it could not be resolved to a full commit hash — " +
			"CI cannot be tied to it")
	}
	return bb, pull, stderr, nil
}

func bitbucketReadRefusal(st *state, why string) *core.RefusalError {
	return st.withWarnings(&core.RefusalError{
		Code:    waitReadCode,
		Message: core.Msgf("could not read live pull request state for %s"+hashSep+"%s: %s", st.repo, st.pr, firstLine(why)),
	})
}

func cmpFirst(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// bitbucketLiveMap folds one pull request onto the advisory's canonical keys.
// A state or draft flag the host did not give is no read at all.
func bitbucketLiveMap(pull *postcore.BitbucketPull) (map[string]any, bool) {
	state, ok := bitbucket.PullState(pull.Doc)
	draft, isBool := pull.Doc["draft"].(bool)
	if !ok || !isBool {
		return nil, false
	}
	body := ""
	if summary, ok := pull.Doc["summary"].(map[string]any); ok {
		body = jq.StrOf(summary["raw"])
	}
	return map[string]any{
		keyIsDraft: draft, keyState: state, keyBody: body, keyHeadRefOid: pull.Head,
		keyMergeable: mergeUnknown, keyMergeState: mergeUnknown,
	}, true
}

// bitbucketMergeability reads the merge checks and settles the two merge
// fields. Git mergeability the host could not establish is not a pass: it is
// a signal nobody could read, and it blocks.
func bitbucketMergeability(ctx context.Context, st *state, bb *postcore.BitbucketPR) {
	rows, stderr, err := bb.List(ctx, "/mergeability/checks")
	if err != nil {
		bitbucketMergeUnknown(st, cmpFirst(firstLine(stderr), err.Error()))
		return
	}
	mergeable, blocked, why := bitbucketMergeChecks(rows)
	st.live[keyMergeable] = mergeable
	switch {
	case blocked:
		st.live[keyMergeState] = "BLOCKED"
	case mergeable == mergeMergeable:
		st.live[keyMergeState] = mergeClean
	}
	if why != "" {
		bitbucketMergeUnknown(st, why)
	}
}

func bitbucketMergeUnknown(st *state, why string) {
	st.blockers = append(st.blockers, Blocker{
		Kind:   kindSignalUnknown,
		Detail: "could not establish git mergeability: " + why,
		Action: "re-run ready; if it persists, check the pull request's merge checks on the host",
	})
}

// bitbucketMergeChecks reads the merge checks: the git check's verdict, whether
// any check blocks the merge, and why mergeability is unknown when it is.
func bitbucketMergeChecks(rows []map[string]any) (mergeable string, blocked bool, why string) {
	git, blocked, why := bitbucketScanChecks(rows)
	if why != "" {
		return mergeUnknown, blocked, why
	}
	mergeable, why = bitbucketGitVerdict(git)
	return mergeable, blocked, why
}

// bitbucketScanChecks finds the one git mergeability check and whether any
// check blocks. A row it cannot read, or a missing or doubled git check, is
// the reason the answer cannot settle mergeability.
func bitbucketScanChecks(rows []map[string]any) (git map[string]any, blocked bool, why string) {
	var gits []map[string]any
	for _, row := range rows {
		kind, isBlocking, ok := bitbucketCheckRow(row)
		if !ok {
			return nil, false, "a merge check is unreadable"
		}
		blocked = blocked || isBlocking
		if kind == bitbucketGitCheck {
			gits = append(gits, row)
		}
	}
	switch len(gits) {
	case 1:
		return gits[0], blocked, ""
	case 0:
		return nil, blocked, "the answer carries no git mergeability check"
	}
	return nil, blocked, "the answer carries two git mergeability checks"
}

// bitbucketCheckRow reads the two facts every merge check must carry.
func bitbucketCheckRow(row map[string]any) (kind string, blocking, ok bool) {
	blocking, hasBlocking := row["blocking"].(bool)
	kind, hasKind := row["type"].(string)
	return kind, blocking, hasBlocking && hasKind
}

// bitbucketGitVerdict maps the git check onto the canonical mergeable value.
// Any answer but a clean pass or a plain conflict is unknown, with its reason.
func bitbucketGitVerdict(git map[string]any) (mergeable, why string) {
	status, reason := jq.StrOf(git["status"]), jq.StrOf(git["reason"])
	switch {
	case status == "PASSED" && reason == "clean":
		return mergeMergeable, ""
	case status == bitbucketStateFailed && reason == "conflicts":
		return mergeConflicting, ""
	}
	return mergeUnknown, "the git check is " + cmpFirst(strings.ToLower(status), "unreadable") + cmpPrefix(" (", reason, ")")
}

func cmpPrefix(prefix, value, suffix string) string {
	if value == "" {
		return ""
	}
	return prefix + value + suffix
}

// bitbucketChecks tallies the head's commit statuses. A read that did not
// answer, or that cannot be tied to the head, is an error: it must never count
// as a head with no checks.
func bitbucketChecks(ctx context.Context, st *state) error {
	rows, err := bitbucketHeadStatuses(ctx, st)
	if err != nil {
		return err
	}
	failNames := []string{}
	for _, row := range rows {
		if bitbucketFailed(row) {
			st.ciFail++
			failNames = append(failNames, cmpFirst(jq.StrOf(row[keyStatusKey]), "null"))
		}
	}
	st.ciTotal = len(rows)
	appendCIFailing(st, failNames)
	return nil
}

func bitbucketFailed(row map[string]any) bool {
	state := jq.StrOf(row[keyStatusState])
	return state == bitbucketStateFailed || state == bitbucketStateStopped
}

func bitbucketHeadStatuses(ctx context.Context, st *state) ([]map[string]any, error) {
	bb, ref := postcore.OpenBitbucket(st.commander(), st.env(), st.repo, st.pr)
	if ref != nil {
		return nil, unreadChecks(ref.Message)
	}
	pull := postcore.BitbucketPull{Head: liveString(st.live, keyHeadRefOid)}
	return bitbucketStatusesOf(ctx, bb, &pull)
}

// bitbucketStatusesOf lists the statuses the pull request carries for its
// head. The list covers every commit pushed to it, so each row is tied to the
// head by the commit its link names: a whole hash must equal the head, and an
// abbreviation is resolved to a whole one, never compared as written. A status
// that cannot be bound makes the read unknown rather than a smaller list.
func bitbucketStatusesOf(ctx context.Context, bb *postcore.BitbucketPR, pull *postcore.BitbucketPull) ([]map[string]any, error) {
	if pull.Head == "" {
		return nil, unreadChecks("the head commit hash could not be resolved")
	}
	rows, stderr, err := bb.List(ctx, bitbucketStatusPage)
	if err != nil {
		return nil, unreadChecks(cmpFirst(stderr, err.Error()))
	}
	return bitbucketKeepHead(ctx, bb, pull, rows)
}

// bitbucketKeepHead keeps the rows that belong to the head.
func bitbucketKeepHead(
	ctx context.Context, bb *postcore.BitbucketPR, pull *postcore.BitbucketPull, rows []map[string]any,
) ([]map[string]any, error) {
	kept := []map[string]any{}
	resolved := map[string]string{}
	for _, row := range rows {
		isHead, err := bitbucketBindStatus(ctx, bb, pull, row, resolved)
		if err != nil {
			return nil, unreadChecks(err.Error())
		}
		if isHead {
			kept = append(kept, row)
		}
	}
	return kept, nil
}

// bitbucketStatusStates is the host's whole state vocabulary for a status.
var bitbucketStatusStates = []string{"INPROGRESS", "SUCCESSFUL", bitbucketStateFailed, bitbucketStateStopped}

// bitbucketBindStatus ties one status to the head. A status that names no
// commit, or a head status whose state is not one the host defines, is no
// reading: it must never count as a pass, or as no status at all.
func bitbucketBindStatus(
	ctx context.Context, bb *postcore.BitbucketPR, pull *postcore.BitbucketPull, row map[string]any, resolved map[string]string,
) (bool, error) {
	hash, ok := bitbucketStatusCommit(row)
	if !ok {
		return false, jq.NewErr("a status names no commit")
	}
	isHead, err := bitbucketIsHead(ctx, bb, pull, hash, resolved)
	if err != nil || !isHead {
		return false, err
	}
	if state, named := row[keyStatusState].(string); !named || !slices.Contains(bitbucketStatusStates, state) {
		return false, jq.NewErr("a status carries no state the host defines")
	}
	return true, nil
}

func bitbucketIsHead(
	ctx context.Context, bb *postcore.BitbucketPR, pull *postcore.BitbucketPull, hash string, resolved map[string]string,
) (bool, error) {
	switch {
	case bitbucket.WholeHash(hash):
		return hash == pull.Head, nil
	case !strings.HasPrefix(pull.Head, hash):
		// A commit whose own prefix is not the head's is another commit.
		return false, nil
	}
	full, seen := resolved[hash]
	if !seen {
		if len(resolved) >= bitbucketMaxCommits {
			return false, bitbucket.ErrHeadUnknown
		}
		var err error
		if full, err = bb.Commit(ctx, hash); err != nil {
			return false, jq.Sealed("resolve status commit", err)
		}
		resolved[hash] = full
	}
	return full == pull.Head, nil
}

// bitbucketStatusCommit reads the commit a status names from its link.
func bitbucketStatusCommit(row map[string]any) (string, bool) {
	links, _ := jq.AsMap(row["links"])
	commit, _ := jq.AsMap(links["commit"])
	href := jq.StrOf(commit["href"])
	_, hash, found := strings.Cut(href, "/commit/")
	hash = strings.TrimSuffix(hash, "/")
	return hash, found && bitbucket.CommitHash(hash)
}
