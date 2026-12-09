package azure

import (
	"cmp"
	"encoding/json"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The live reads `ready`, `pr-wait`, `calibrate` and the resolve and reply
// writes share. Every decoder here answers false for a document that is not
// the documented shape, and a caller turns that into an error: an Azure answer
// verdict cannot read is never a shorter list and never a default.

// Pull-request states as the gates spell them, folded from Azure's own.
const (
	StateOpen   = "OPEN"
	StateMerged = "MERGED"
	StateClosed = "CLOSED"
)

// stateByStatus folds `status` onto the canonical state words.
var stateByStatus = map[string]string{
	"active": StateOpen, "completed": StateMerged, "abandoned": StateClosed,
}

// Merge verdicts as the gates spell them, folded from `mergeStatus`.
const (
	MergeMergeable   = "MERGEABLE"
	MergeConflicting = "CONFLICTING"
	MergeBlocked     = "BLOCKED"
	MergeUnknown     = "UNKNOWN"
)

// The `mergeStatus` values that are not an answer yet: the merge has not been
// computed for the current source, so CI cannot be tied to it either.
const (
	mergeQueued = "queued"
	mergeNotSet = "notSet"
)

// PullDoc is one pull request as the live gates read it.
type PullDoc struct {
	State     string
	Merge     string
	Head      string
	Body      string
	ProjectID string
	AuthorID  string
	// MergeStatus is the host's own word, kept for the CI rule that waits on a
	// merge still being computed.
	MergeStatus string
	Draft       bool
}

// DecodePullDoc reads the pull request. A state Azure does not define is no
// read, and neither is a document with no draft flag: ready leans on it, so an
// absent flag is never taken to mean false.
func DecodePullDoc(raw string) (PullDoc, bool) {
	var doc struct {
		IsDraft               *bool  `json:"isDraft"`
		Status                string `json:"status"`
		MergeStatus           string `json:"mergeStatus"`
		Description           string `json:"description"`
		LastMergeSourceCommit struct {
			CommitID string `json:"commitId"`
		} `json:"lastMergeSourceCommit"`
		Repository struct {
			Project struct {
				ID string `json:"id"`
			} `json:"project"`
		} `json:"repository"`
		CreatedBy struct {
			ID string `json:"id"`
		} `json:"createdBy"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return PullDoc{}, false
	}
	state, ok := stateByStatus[doc.Status]
	if !ok || doc.IsDraft == nil {
		return PullDoc{}, false
	}
	return PullDoc{
		State: state, Merge: mergeOf(doc.MergeStatus), Head: doc.LastMergeSourceCommit.CommitID,
		Body: doc.Description, ProjectID: doc.Repository.Project.ID, AuthorID: doc.CreatedBy.ID,
		MergeStatus: doc.MergeStatus, Draft: *doc.IsDraft,
	}, true
}

// mergeOf folds `mergeStatus`: only a clean merge and a conflict are answers,
// a policy rejection blocks, and anything else cannot be told.
func mergeOf(status string) string {
	switch status {
	case "succeeded":
		return MergeMergeable
	case "conflicts":
		return MergeConflicting
	case "rejectedByPolicy":
		return MergeBlocked
	}
	return MergeUnknown
}

// Iteration is one pushed state of the pull request.
type Iteration struct {
	// Source is the commit the iteration was pushed at.
	Source string
	ID     int
}

// listRows reads one list answer: a body that parses, carries its list, and
// whose `count`, when it gives one, is the number of rows it sent. Anything
// else is a list cut short, and none of it may stand for the whole.
func listRows[T any](raw string) ([]T, bool) {
	var doc struct {
		Count *int `json:"count"`
		Value []T  `json:"value"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil || doc.Value == nil || countMismatch(doc.Count, len(doc.Value)) {
		return nil, false
	}
	return doc.Value, true
}

type iterationRow struct {
	SourceRefCommit struct {
		CommitID string `json:"commitId"`
	} `json:"sourceRefCommit"`
	ID int `json:"id"`
}

func (r *iterationRow) valid() bool { return r.ID > 0 && r.SourceRefCommit.CommitID != "" }

// DecodeLatestIteration reads the iteration list and names the newest one. A
// pull request always has one, so an empty list, a row with no id or commit,
// or a count that disagrees with the rows is no answer.
func DecodeLatestIteration(raw string) (Iteration, bool) {
	list, ok := listRows[iterationRow](raw)
	if !ok || len(list) == 0 || !distinctValid(list) {
		return Iteration{}, false
	}
	newest := slices.MaxFunc(list, func(a, b iterationRow) int { return cmp.Compare(a.ID, b.ID) })
	return Iteration{ID: newest.ID, Source: newest.SourceRefCommit.CommitID}, true
}

// distinctValid reports rows that each carry an id and a commit, no id twice:
// a repeated id would let list order pick the newest iteration.
func distinctValid(list []iterationRow) bool {
	seen := make(map[int]bool, len(list))
	for i := range list {
		if !list[i].valid() || seen[list[i].ID] {
			return false
		}
		seen[list[i].ID] = true
	}
	return true
}

// countMismatch reports a `count` the host gave that is not the number of rows
// it sent, which is how a list cut short announces itself.
func countMismatch(count *int, rows int) bool {
	return count != nil && *count != rows
}

// TiedHead names the head the gates compare: the source the merge was last
// computed for, and only when it is also the newest iteration's. Any other
// pair is a pull request in motion, whose head cannot be named.
func TiedHead(doc *PullDoc, latest Iteration) string {
	if doc.Head == "" || doc.Head != latest.Source {
		return ""
	}
	return doc.Head
}

// CommitStatus is one status posted on the pull request.
type CommitStatus struct {
	Genre string
	Name  string
	State string
	// Iteration is the iteration the status was posted for, 0 when it was
	// posted for the pull request as a whole.
	Iteration int
	ID        int
}

// Key is the status's display name, genre/name.
func (s CommitStatus) Key() string {
	if s.Genre == "" {
		return s.Name
	}
	return s.Genre + "/" + s.Name
}

// statusIdentity is what a newer post replaces: the pair itself, since two
// different pairs can spell the same display name.
type statusIdentity struct{ genre, name string }

func (s CommitStatus) identity() statusIdentity { return statusIdentity{s.Genre, s.Name} }

type statusRow struct {
	IterationID *int   `json:"iterationId"`
	ID          *int   `json:"id"`
	State       string `json:"state"`
	Context     struct {
		Genre string `json:"genre"`
		Name  string `json:"name"`
	} `json:"context"`
}

// status reads one row. The id orders two posts of one name, so a row without a
// positive one cannot be placed against its twin and is no answer.
func (r *statusRow) status() (CommitStatus, bool) {
	if r.Context.Name == "" || r.State == "" || r.ID == nil || *r.ID <= 0 {
		return CommitStatus{}, false
	}
	status := CommitStatus{Genre: r.Context.Genre, Name: r.Context.Name, State: r.State, ID: *r.ID}
	if r.IterationID != nil {
		status.Iteration = *r.IterationID
	}
	return status, true
}

// DecodeStatuses reads the pull request statuses. A row that names no status
// or no state is no answer.
func DecodeStatuses(raw string) ([]CommitStatus, bool) {
	list, ok := listRows[statusRow](raw)
	if !ok {
		return nil, false
	}
	out := make([]CommitStatus, 0, len(list))
	for i := range list {
		status, ok := list[i].status()
		if !ok {
			return nil, false
		}
		out = append(out, status)
	}
	return out, true
}

// Evaluation is one branch-policy evaluation on the pull request.
type Evaluation struct {
	Name     string
	TypeID   string
	Status   string
	Blocking bool
	Enabled  bool
	Deleted  bool
}

// EvaluationsTop is the most evaluations one pull request is read with.
// `az rest` hands back the body and never the response headers, so a
// continuation header cannot be read: the read asks for one row more than
// this, and a page that fills that extra row, or one that names a continuation
// token itself, is cut short. A complete answer of exactly this many rows
// passes.
const EvaluationsTop = 100

// The one preview version the policy evaluations read is pinned to. The API has
// no released version, so any other answer shape is unreadable.
const evaluationsQuery = "api-version=7.1-preview.1"

var projectIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// EvaluationsURL is the policy evaluations list of one pull request. The
// project id is spliced into the artifact id, so only a GUID is accepted.
func (t Target) EvaluationsURL(projectID string) (string, bool) {
	if !projectIDPattern.MatchString(projectID) {
		return "", false
	}
	artifact := "vstfs:///CodeReview/CodeReviewId/" + projectID + slash + strconv.Itoa(t.PR)
	return t.Org + slash + url.PathEscape(t.Project) + "/_apis/policy/evaluations?artifactId=" +
		url.QueryEscape(artifact) + "&$top=" + strconv.Itoa(EvaluationsTop+1) + "&" + evaluationsQuery, true
}

// The evaluation statuses Azure defines.
const (
	evalApproved      = "approved"
	evalRejected      = "rejected"
	evalBroken        = "broken"
	evalQueued        = "queued"
	evalRunning       = "running"
	evalNotApplicable = "notApplicable"
)

type evaluationRow struct {
	Configuration *struct {
		IsEnabled  *bool `json:"isEnabled"`
		IsBlocking *bool `json:"isBlocking"`
		IsDeleted  *bool `json:"isDeleted"`
		Type       struct {
			ID          string `json:"id"`
			DisplayName string `json:"displayName"`
		} `json:"type"`
		Settings struct {
			DisplayName string `json:"displayName"`
		} `json:"settings"`
	} `json:"configuration"`
	Status string `json:"status"`
}

// evaluation reads one row. Every field a verdict leans on must be present: a
// flag left out is not a default.
func (r *evaluationRow) evaluation() (Evaluation, bool) {
	cfg := r.Configuration
	if cfg == nil || cfg.IsEnabled == nil || cfg.IsBlocking == nil || cfg.IsDeleted == nil || cfg.Type.ID == "" || r.Status == "" {
		return Evaluation{}, false
	}
	name := cmp.Or(cfg.Settings.DisplayName, cfg.Type.DisplayName, cfg.Type.ID)
	return Evaluation{
		Name: name, TypeID: cfg.Type.ID, Status: r.Status,
		Enabled: *cfg.IsEnabled, Blocking: *cfg.IsBlocking, Deleted: *cfg.IsDeleted,
	}, true
}

// continues reports a continuation token the body names: the list goes on past
// this page, and nothing here may stand for it.
func continues(token json.RawMessage) bool {
	t := strings.TrimSpace(string(token))
	return t != "" && t != "null" && t != `""`
}

// DecodeEvaluations reads one evaluations page. A row that does not carry the
// documented shape, a page as long as the one asked for, and a continuation
// token in the body are all no answer: none may stand for the whole list.
func DecodeEvaluations(raw string) ([]Evaluation, bool) {
	var doc struct {
		Count             *int            `json:"count"`
		ContinuationToken json.RawMessage `json:"continuationToken"`
		Value             []evaluationRow `json:"value"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil || doc.Value == nil || continues(doc.ContinuationToken) {
		return nil, false
	}
	if len(doc.Value) > EvaluationsTop || countMismatch(doc.Count, len(doc.Value)) {
		return nil, false
	}
	out := make([]Evaluation, 0, len(doc.Value))
	for i := range doc.Value {
		eval, ok := doc.Value[i].evaluation()
		if !ok {
			return nil, false
		}
		out = append(out, eval)
	}
	return out, true
}

// The policy type ids a CI verdict reads. The four review-style ones never
// count as CI; every other id does, so a policy verdict has never heard of can
// hold a pull request that is not ready rather than let it through.
const (
	policyBuild         = "0609b952-1397-4640-95ec-e00a01b2c241"
	policyMinApprovals  = "fa4e907d-c16b-4a4c-9dfa-4906e5d171dd"
	policyRequiredRevs  = "fd2167ab-b0be-447a-8ec8-39368250530e"
	policyWorkItemLinks = "40e92b44-2fe1-4dd6-b3d8-74a9c21d0c6e"
	policyMergeStrategy = "fa4e907d-c16b-4a4c-9dfa-4916e5d171ab"
)

var nonCIPolicies = []string{policyMinApprovals, policyRequiredRevs, policyWorkItemLinks, policyMergeStrategy}

// Check states: the one vocabulary the two gates fold every CI fact onto.
const (
	CheckPass    = "pass"
	CheckFail    = "fail"
	CheckPending = "pending"
	// CheckUnknown is a fact verdict cannot tie to the head or cannot read; it
	// never counts as a pass and never as the absence of a check.
	CheckUnknown = "unknown"
)

// Check is one CI fact, a policy evaluation or a status, in the shared words.
type Check struct {
	Name  string
	State string
}

// CIInput is everything one CI verdict reads.
type CIInput struct {
	Pull        PullDoc
	Latest      Iteration
	Statuses    []CommitStatus
	Evaluations []Evaluation
}

// CIUnknown is why no CI read can be trusted for this pull request yet, or "":
// the head cannot be named, or the merge is still being computed for it. A
// caller asks before it reads a single policy or status.
func CIUnknown(pull *PullDoc, latest Iteration) string {
	if TiedHead(pull, latest) == "" {
		return "the pull request head is not the newest iteration's source commit"
	}
	if pull.MergeStatus == "" || pull.MergeStatus == mergeQueued || pull.MergeStatus == mergeNotSet {
		return "the host is still computing the merge for this head"
	}
	return ""
}

// CI folds the pull request's blocking policies and statuses into one list of
// checks, and reports why none of it can be trusted when the head cannot be
// named or the merge is still being computed. A non-empty unknown means the
// whole read stands for nothing.
func CI(in *CIInput) (checks []Check, unknown string) {
	if why := CIUnknown(&in.Pull, in.Latest); why != "" {
		return nil, why
	}
	statuses := headStatuses(in.Statuses, in.Latest.ID)
	tied := slices.ContainsFunc(statuses, func(s CommitStatus) bool { return s.Iteration == in.Latest.ID && s.State == statusSucceeded })
	for i := range in.Evaluations {
		if check, ok := evaluationCheck(&in.Evaluations[i], tied); ok {
			checks = append(checks, check)
		}
	}
	for _, status := range statuses {
		checks = append(checks, Check{Name: status.Key(), State: statusState(status)})
	}
	return checks, ""
}

// headStatuses keeps the newest status of each name among those that can speak
// for the head: the ones posted for the newest iteration or for the pull
// request as a whole. A status for an older iteration says nothing about it.
func headStatuses(all []CommitStatus, latest int) []CommitStatus {
	newest := map[statusIdentity]CommitStatus{}
	for _, status := range all {
		if speaksForHead(status, latest) {
			keepNewer(newest, status)
		}
	}
	out := slices.Collect(maps.Values(newest))
	slices.SortFunc(out, func(a, b CommitStatus) int {
		return cmp.Or(strings.Compare(a.Key(), b.Key()), strings.Compare(a.Genre, b.Genre))
	})
	return out
}

// keepNewer stores a status unless a newer one of the same name is held.
func keepNewer(held map[statusIdentity]CommitStatus, status CommitStatus) {
	if prior, seen := held[status.identity()]; !seen || status.ID > prior.ID {
		held[status.identity()] = status
	}
}

// speaksForHead reports a status posted for the newest iteration or for the
// pull request as a whole.
func speaksForHead(status CommitStatus, latest int) bool {
	return status.Iteration == 0 || status.Iteration == latest
}

const statusSucceeded = "succeeded"

// statusState folds one status state. A success posted for the pull request
// and not for an iteration is not tied to the head, so it is unknown.
func statusState(status CommitStatus) string {
	switch status.State {
	case statusSucceeded:
		if status.Iteration == 0 {
			return CheckUnknown
		}
		return CheckPass
	case "notApplicable":
		return CheckPass
	case "failed", "error":
		return CheckFail
	case "pending", "notSet":
		return CheckPending
	}
	return CheckUnknown
}

// evaluationCheck folds one policy evaluation. Only an enabled, blocking,
// undeleted one that is not a known review policy is a CI row. An approved
// build says nothing about which commit it built, so it passes only when a
// status posted for the newest iteration vouches for the head.
func evaluationCheck(eval *Evaluation, tied bool) (Check, bool) {
	if !eval.Enabled || !eval.Blocking || eval.Deleted || slices.Contains(nonCIPolicies, eval.TypeID) {
		return Check{}, false
	}
	state := CheckUnknown
	switch eval.Status {
	case evalApproved:
		state = CheckPass
		if eval.TypeID == policyBuild && !tied {
			state = CheckUnknown
		}
	case evalNotApplicable:
		state = CheckPass
	case evalRejected, evalBroken:
		state = CheckFail
	case evalQueued, evalRunning:
		state = CheckPending
	}
	return Check{Name: eval.Name, State: state}, true
}

// Reviewer is one reviewer and their vote.
type Reviewer struct {
	ID   string
	Vote int
}

type reviewerRow struct {
	Vote *int   `json:"vote"`
	ID   string `json:"id"`
}

// DecodeReviewers reads the reviewer list. No reviewers is a real answer, a
// document with no list is not.
func DecodeReviewers(raw string) ([]Reviewer, bool) {
	list, ok := listRows[reviewerRow](raw)
	if !ok {
		return nil, false
	}
	out := make([]Reviewer, 0, len(list))
	for _, row := range list {
		if row.ID == "" || row.Vote == nil {
			return nil, false
		}
		out = append(out, Reviewer{ID: row.ID, Vote: *row.Vote})
	}
	slices.SortFunc(out, func(a, b Reviewer) int { return strings.Compare(a.ID, b.ID) })
	return out, true
}

// ReviewersURL is the reviewer list of the pull request.
func (t Target) ReviewersURL() string { return t.Base() + "/reviewers?" + APIQuery }

// IterationsURL is the iteration list of the pull request.
func (t Target) IterationsURL() string { return t.Base() + "/iterations?" + APIQuery }

// StatusesURL is the status list of the pull request.
func (t Target) StatusesURL() string { return t.Base() + "/statuses?" + APIQuery }

// ThreadURL is the one thread a resolve patches and a reply posts under. The
// id is spliced into the path, so only a positive integer reaches it.
func (t Target) ThreadURL(threadID string) (string, bool) {
	if !positiveInt(threadID) {
		return "", false
	}
	return t.Base() + "/threads/" + threadID + "?" + APIQuery, true
}

// ThreadCommentsURL is where a reply is created under one thread.
func (t Target) ThreadCommentsURL(threadID string) (string, bool) {
	if !positiveInt(threadID) {
		return "", false
	}
	return t.Base() + "/threads/" + threadID + "/comments?" + APIQuery, true
}

// PositiveID reports one id the URL and body builders may splice in.
func PositiveID(s string) bool { return positiveInt(s) }

func positiveInt(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n > 0 && strconv.Itoa(n) == s
}

// changedTop is how many changed files one compare read asks for.
const changedTop = 1000

var commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// WholeCommit reports a full lowercase commit id, the only kind spliced into a
// compare URL.
func WholeCommit(sha string) bool { return commitPattern.MatchString(sha) }

// DiffURL is the compare of two commits. Only whole commit ids reach it.
func (t Target) DiffURL(from, to string) (string, bool) {
	if !WholeCommit(from) || !WholeCommit(to) {
		return "", false
	}
	return t.Org + slash + url.PathEscape(t.Project) + "/_apis/git/repositories/" + url.PathEscape(t.Repo) +
		"/diffs/commits?baseVersion=" + from + "&baseVersionType=commit&targetVersion=" + to +
		"&targetVersionType=commit&$top=" + strconv.Itoa(changedTop) + "&" + APIQuery, true
}

// DecodeChangedFiles reads the files one compare touched. A compare that does
// not say it carries every change is cut short, and so is no answer.
func DecodeChangedFiles(raw string) ([]string, bool) {
	var doc struct {
		AllChangesIncluded *bool `json:"allChangesIncluded"`
		Changes            []struct {
			Item struct {
				Path string `json:"path"`
			} `json:"item"`
		} `json:"changes"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil || doc.Changes == nil ||
		doc.AllChangesIncluded == nil || !*doc.AllChangesIncluded {
		return nil, false
	}
	out := make([]string, 0, len(doc.Changes))
	for _, change := range doc.Changes {
		path := strings.TrimPrefix(change.Item.Path, slash)
		if path == "" {
			return nil, false
		}
		out = append(out, path)
	}
	return out, true
}

// Likers reads the account ids that liked one comment. A comment nobody liked
// carries no list, and an entry with no id is a read verdict cannot trust.
func Likers(comment map[string]any) ([]string, bool) {
	raw, present := comment["usersLiked"]
	if !present || raw == nil {
		return []string{}, true
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(list))
	for _, el := range list {
		user, isMap := el.(map[string]any)
		id := str(user["id"])
		if !isMap || id == "" {
			return nil, false
		}
		out = append(out, id)
	}
	return out, true
}

// DeletedCount is how many of one thread's comments the host has soft-deleted.
// A deletion leaves the comment in the list, so the total does not move; this
// count is what lets a waiter see the reply that went away.
func DeletedCount(thread map[string]any) int {
	list, ok := thread["comments"].([]any)
	if !ok {
		return 0
	}
	deleted := 0
	for _, el := range list {
		if c, ok := el.(map[string]any); ok && c["isDeleted"] == true {
			deleted++
		}
	}
	return deleted
}

// CommentCount is how many comments one thread carries, deleted ones included:
// an added reply moves it.
func CommentCount(thread map[string]any) int {
	if list, ok := thread["comments"].([]any); ok {
		return len(list)
	}
	return 0
}
