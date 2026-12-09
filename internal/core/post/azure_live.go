package postcore

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/stainless-code/verdict/internal/azure"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

// AzurePR is one pull request's live read surface for the gates: the same
// `az rest` transport, completeness rules and org allowlist post uses.
type AzurePR struct {
	cmdr   Commander
	target azure.Target
}

// OpenAzure validates the target before any `az` call is spawned or any token
// is bought: the organization allowlist runs first.
func OpenAzure(cmdr Commander, env map[string]string, repo, pr string) (*AzurePR, *core.RefusalError) {
	target, ref := azure.Resolve(env, repo, pr)
	if ref != nil {
		return nil, azureRefusalOf(ref)
	}
	return &AzurePR{cmdr: cmdr, target: target}, nil
}

// Pull reads the pull request. A state the host does not define is an error,
// never a default. stderr is the host's own words for the caller that stages
// them.
func (a *AzurePR) Pull(ctx context.Context) (doc azure.PullDoc, stderr string, err error) {
	raw, stderr, err := azureRead(ctx, a.cmdr, a.target.PullURL())
	if err != nil {
		return azure.PullDoc{}, stderr, err
	}
	doc, ok := azure.DecodePullDoc(raw)
	if !ok {
		return azure.PullDoc{}, stderr, shapeError("azure pull request unreadable")
	}
	return doc, stderr, nil
}

// Head names the head the gates compare: the commit the merge was last
// computed for, and only while it is also the newest iteration's source.
// A pull request in motion has no head, which reads as an empty string and
// never as an error.
func (a *AzurePR) Head(ctx context.Context, doc *azure.PullDoc) (head string, latest azure.Iteration, err error) {
	latest, err = a.latestIteration(ctx)
	if err != nil {
		return "", azure.Iteration{}, err
	}
	return azure.TiedHead(doc, latest), latest, nil
}

func (a *AzurePR) latestIteration(ctx context.Context) (azure.Iteration, error) {
	raw, _, err := azureRead(ctx, a.cmdr, a.target.IterationsURL())
	if err != nil {
		return azure.Iteration{}, err
	}
	latest, ok := azure.DecodeLatestIteration(raw)
	if !ok {
		return azure.Iteration{}, shapeError("azure iteration list unreadable")
	}
	return latest, nil
}

// CI reads the statuses and the policy evaluations of one pull request and
// folds them onto checks. unknown is the reason the whole read cannot be
// trusted, when it cannot. A failed, cut or shapeless read is an error.
func (a *AzurePR) CI(ctx context.Context, doc *azure.PullDoc) (checks []azure.Check, unknown string, err error) {
	latest, err := a.latestIteration(ctx)
	if err != nil {
		return nil, "", err
	}
	return a.CIAt(ctx, doc, latest)
}

// CIAt is CI for a caller that already read the newest iteration, which is
// what Head returns. The head is still tied here: the document's head must be
// that iteration's source, or nothing is read.
func (a *AzurePR) CIAt(ctx context.Context, doc *azure.PullDoc, latest azure.Iteration) (checks []azure.Check, unknown string, err error) {
	if why := azure.CIUnknown(doc, latest); why != "" {
		return nil, why, nil
	}
	in := &azure.CIInput{Pull: *doc, Latest: latest}
	if in.Statuses, err = a.statuses(ctx); err != nil {
		return nil, "", err
	}
	if in.Evaluations, err = a.evaluations(ctx, doc.ProjectID); err != nil {
		return nil, "", err
	}
	checks, unknown = azure.CI(in)
	return checks, unknown, nil
}

func (a *AzurePR) statuses(ctx context.Context) ([]azure.CommitStatus, error) {
	raw, _, err := azureRead(ctx, a.cmdr, a.target.StatusesURL())
	if err != nil {
		return nil, err
	}
	rows, ok := azure.DecodeStatuses(raw)
	if !ok {
		return nil, shapeError("azure status list unreadable")
	}
	return rows, nil
}

func (a *AzurePR) evaluations(ctx context.Context, projectID string) ([]azure.Evaluation, error) {
	url, ok := a.target.EvaluationsURL(projectID)
	if !ok {
		return nil, shapeError("azure pull request names no project id to read policies by")
	}
	raw, _, err := azureRead(ctx, a.cmdr, url)
	if err != nil {
		return nil, err
	}
	rows, ok := azure.DecodeEvaluations(raw)
	if !ok {
		return nil, shapeError("azure policy evaluations unreadable, or longer than one page")
	}
	return rows, nil
}

// Reviewers reads every reviewer and their vote.
func (a *AzurePR) Reviewers(ctx context.Context) ([]azure.Reviewer, error) {
	raw, _, err := azureRead(ctx, a.cmdr, a.target.ReviewersURL())
	if err != nil {
		return nil, err
	}
	rows, ok := azure.DecodeReviewers(raw)
	if !ok {
		return nil, shapeError("azure reviewer list unreadable")
	}
	return rows, nil
}

// Threads reads every thread as the host gives it, for a caller that matches
// on the raw rows.
func (a *AzurePR) Threads(ctx context.Context) ([]map[string]any, error) {
	return azureThreadList(ctx, a.cmdr, a.target)
}

// ChangedFiles lists the files the commits between two heads touched. Only
// whole commit ids reach the URL, and a compare the host says it cut short is
// an error.
func (a *AzurePR) ChangedFiles(ctx context.Context, from, to string) ([]string, error) {
	url, ok := a.target.DiffURL(from, to)
	if !ok {
		return nil, shapeError("azure compare needs whole commit ids")
	}
	raw, _, err := azureRead(ctx, a.cmdr, url)
	if err != nil {
		return nil, err
	}
	files, ok := azure.DecodeChangedFiles(raw)
	if !ok {
		return nil, shapeError("azure compare unreadable, or cut short")
	}
	return files, nil
}

// azureThreadStatusFixed is the status a resolve writes: the documented
// "resolved" value.
const azureThreadStatusFixed = "fixed"

// resolveThread closes one thread as fixed. Every part of the target is
// checked before the first `az` call, so a bad org, project, repository, pull
// request or thread id never costs a token. The answer is read back: a write
// the host acknowledged with another status is not a resolve.
func (azureHost) resolveThread(ctx context.Context, cmdr Commander, env map[string]string,
	repo, pr, threadID string,
) error {
	url, ref := azureThreadTarget(env, repo, pr, threadID, azure.Target.ThreadURL)
	if ref != nil {
		return ref
	}
	res, err := azureWrite(ctx, cmdr, azMethodPatch, url, jq.NewObj("status", azureThreadStatusFixed).MarshalPretty())
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return azureThreadRefusal("did not resolve thread", threadID, azureFailureReason(res))
	}
	if !showsFixed(res.Stdout, threadID) {
		return azureThreadRefusal("did not resolve thread", threadID,
			"the answer does not show it fixed — check the pull request before re-running")
	}
	return nil
}

// showsFixed reports an answer that names this thread and says it is fixed.
func showsFixed(stdout, threadID string) bool {
	var answer map[string]any
	return json.Unmarshal([]byte(stdout), &answer) == nil &&
		azure.ThreadID(answer) == threadID && azure.Status(answer) == azureThreadStatusFixed
}

// replyThread answers one thread's root comment. The thread and the comment it
// answers are both checked before the first `az` call.
func (azureHost) replyThread(ctx context.Context, cmdr Commander, env map[string]string,
	repo, pr, rootID, threadID, body string,
) (string, error) {
	parent, err := strconv.Atoi(rootID)
	if !azure.PositiveID(rootID) || err != nil {
		return "", azureThreadRefusal("could not place a reply under", threadID,
			"its root comment id is not a positive number")
	}
	url, ref := azureThreadTarget(env, repo, pr, threadID, azure.Target.ThreadCommentsURL)
	if ref != nil {
		return "", ref
	}
	payload := jq.NewObj("content", body, "parentCommentId", parent, "commentType", azureCommentTypeText)
	res, err := azureWrite(ctx, cmdr, azMethodPost, url, payload.MarshalPretty())
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", azureThreadRefusal("did not reply to thread", threadID, azureFailureReason(res))
	}
	return replyID(res.Stdout)
}

// azureThreadTarget resolves the pull position and builds one thread URL
// under it.
func azureThreadTarget(
	env map[string]string, repo, pr, threadID string, build func(azure.Target, string) (string, bool),
) (string, *core.RefusalError) {
	target, ref := azure.Resolve(env, repo, pr)
	if ref != nil {
		return "", azureRefusalOf(ref)
	}
	url, ok := build(target, threadID)
	if !ok {
		return "", azureThreadRefusal("could not address thread", threadID, "azure needs a positive numeric thread id")
	}
	return url, nil
}

// azureThreadRefusal names a refused thread write.
func azureThreadRefusal(what, threadID, reason string) *core.RefusalError {
	return &core.RefusalError{Code: codeThreadsFailed, Message: core.Msgf("azure %s %s: %s", what, threadID, reason)}
}
