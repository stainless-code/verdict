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

const (
	bitbucketGitCheck     = "git_mergeability_check"
	bitbucketStatusPage   = "/statuses?pagelen=100"
	bitbucketMaxCommits   = 10
	keyStatusKey          = "key"
	keyStatusState        = "state"
	keyUser               = "user"
	keyHeadRefOid         = "headRefOid"
	keyIsDraft            = "isDraft"
	keyState              = keyStatusState
	keyMergeable          = "mergeable"
	keyMergeState         = "mergeStateStatus"
	keyBody               = "body"
	keyNotes              = "notes"
	bitbucketStateFailed  = "FAILED"
	bitbucketStateStopped = "STOPPED"
)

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

func bitbucketMergeChecks(rows []map[string]any) (mergeable string, blocked bool, why string) {
	git, blocked, why := bitbucketScanChecks(rows)
	if why != "" {
		return mergeUnknown, blocked, why
	}
	mergeable, why = bitbucketGitVerdict(git)
	return mergeable, blocked, why
}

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

func bitbucketCheckRow(row map[string]any) (kind string, blocking, ok bool) {
	blocking, hasBlocking := row["blocking"].(bool)
	kind, hasKind := row["type"].(string)
	return kind, blocking, hasBlocking && hasKind
}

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

var bitbucketStatusStates = []string{"INPROGRESS", "SUCCESSFUL", bitbucketStateFailed, bitbucketStateStopped}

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

func bitbucketStatusCommit(row map[string]any) (string, bool) {
	links, _ := jq.AsMap(row["links"])
	commit, _ := jq.AsMap(links["commit"])
	href := jq.StrOf(commit["href"])
	_, hash, found := strings.Cut(href, "/commit/")
	hash = strings.TrimSuffix(hash, "/")
	return hash, found && bitbucket.CommitHash(hash)
}
