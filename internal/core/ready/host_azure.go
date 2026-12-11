package readycore

import (
	"context"
	"strings"

	"github.com/stainless-code/verdict/internal/azure"
	"github.com/stainless-code/verdict/internal/core"
	postcore "github.com/stainless-code/verdict/internal/core/post"
)

const providerAzure = "azure"

const (
	keyAzureProject = "azureProjectId"
	keyAzureMerge   = "azureMergeStatus"
)

func azureLive(ctx context.Context, st *state, dir string) *core.RefusalError {
	read, stderr, ref := azureReadPull(ctx, st)
	writeErrFile(st, dir+"/.ready.err", stderr)
	if ref != nil {
		return ref
	}
	azureMergeability(st, &read.doc)
	applyLive(st, dir)
	return nil
}

type azureRead struct {
	pr   *postcore.AzurePR
	head string
	doc  azure.PullDoc
}

func azureReadPull(ctx context.Context, st *state) (azureRead, string, *core.RefusalError) {
	pr, ref := postcore.OpenAzure(st.commander(), st.env(), st.repo, st.pr)
	if ref != nil {
		return azureRead{}, "", st.withWarnings(ref)
	}
	doc, stderr, err := pr.Pull(ctx)
	if err != nil {
		return azureRead{}, stderr, azureReadRefusal(st, cmpFirst(stderr, err.Error()))
	}
	head, latest, err := pr.Head(ctx, &doc)
	st.azureLatest = latest
	if err != nil {
		st.warn("the azure iteration list could not be read, so the head cannot be named and CI cannot be tied to it: " +
			firstLine(err.Error()))
	} else if head == "" {
		st.warn("the azure pull request head is not the newest iteration's source commit — it is still being pushed or " +
			"merged, so CI cannot be tied to it")
	}
	st.live = map[string]any{
		keyIsDraft: doc.Draft, keyState: doc.State, keyBody: doc.Body, keyHeadRefOid: head,
		keyMergeable: mergeUnknown, keyMergeState: mergeUnknown,
		keyAzureProject: doc.ProjectID, keyAzureMerge: doc.MergeStatus,
	}
	return azureRead{pr: pr, doc: doc, head: head}, stderr, nil
}

func azureReadRefusal(st *state, why string) *core.RefusalError {
	return st.withWarnings(&core.RefusalError{
		Code:    waitReadCode,
		Message: core.Msgf("could not read live pull request state for %s"+hashSep+"%s: %s", st.repo, st.pr, firstLine(why)),
	})
}

func azureMergeability(st *state, doc *azure.PullDoc) {
	switch doc.Merge {
	case azure.MergeMergeable:
		st.live[keyMergeable], st.live[keyMergeState] = mergeMergeable, mergeClean
		return
	case azure.MergeConflicting:
		st.live[keyMergeable] = mergeConflicting
		return
	case azure.MergeBlocked:
		st.live[keyMergeState] = azure.MergeBlocked
		return
	}
	if doc.State != stateOpen || doc.Draft {
		return
	}
	st.blockers = append(st.blockers, Blocker{
		Kind:   kindSignalUnknown,
		Detail: "could not establish git mergeability: the host answers mergeStatus " + cmpFirst(doc.MergeStatus, "none"),
		Action: "re-run ready; if it persists, check the pull request for a conflict on the host",
	})
}

func azureChecks(ctx context.Context, st *state) error {
	checks, unknown, err := azureHeadChecks(ctx, st)
	if err != nil {
		return err
	}
	if unknown != "" {
		return unreadChecks(unknown)
	}
	failNames := []string{}
	var untied []string
	for _, check := range checks {
		switch check.State {
		case azure.CheckFail:
			failNames = append(failNames, check.Name)
		case azure.CheckUnknown:
			untied = append(untied, check.Name)
		}
	}
	if len(untied) > 0 {
		return unreadChecks("cannot tie to the head: " + strings.Join(untied, ", "))
	}
	st.ciFail, st.ciTotal = len(failNames), len(checks)
	appendCIFailing(st, failNames)
	return nil
}

func azureHeadChecks(ctx context.Context, st *state) (checks []azure.Check, unknown string, err error) {
	pr, ref := postcore.OpenAzure(st.commander(), st.env(), st.repo, st.pr)
	if ref != nil {
		return nil, "", unreadChecks(ref.Message)
	}
	doc := azureLiveDoc(st.live)
	if st.azureLatest.ID > 0 {
		checks, unknown, err = pr.CIAt(ctx, &doc, st.azureLatest)
	} else {
		checks, unknown, err = pr.CI(ctx, &doc)
	}
	if err != nil {
		return nil, "", unreadChecks(err.Error())
	}
	return checks, unknown, nil
}

func azureLiveDoc(live map[string]any) azure.PullDoc {
	return azure.PullDoc{
		Head: liveString(live, keyHeadRefOid), ProjectID: liveString(live, keyAzureProject),
		MergeStatus: liveString(live, keyAzureMerge),
	}
}
