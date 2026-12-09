package forgejo

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/curlauth"
	"github.com/stainless-code/verdict/internal/jq"
)

// The pull states the live read folds onto the canonical words.
const (
	StateOpen   = "OPEN"
	StateClosed = "CLOSED"
	StateMerged = "MERGED"
)

// The commit-status states Forgejo defines, plus the one a later release adds.
const (
	StatusPending = "pending"
	StatusSuccess = "success"
	StatusSkipped = "skipped"
)

// PullDoc is the live pull request, reduced to what the gates read. A missing
// state, draft flag, or head is no read at all, so Decode refuses it instead of
// defaulting a field to a value that reads as healthy.
type PullDoc struct {
	// Mergeable is nil when the host did not say.
	Mergeable *bool
	State     string
	Body      string
	Head      string
	// Author is the login that opened the pull request, or empty.
	Author string
	Draft  bool
}

// DecodePullDoc reads one pull request answer.
func DecodePullDoc(raw string) (PullDoc, bool) {
	var doc struct {
		State     *string `json:"state"`
		Merged    *bool   `json:"merged"`
		Draft     *bool   `json:"draft"`
		Mergeable *bool   `json:"mergeable"`
		Head      *struct {
			SHA string `json:"sha"`
		} `json:"head"`
		User *struct {
			Login string `json:"login"`
		} `json:"user"`
		Body string `json:"body"`
	}
	if json.Unmarshal([]byte(raw), &doc) != nil || doc.State == nil || doc.Merged == nil || doc.Draft == nil ||
		doc.Head == nil || !WholeSHA(doc.Head.SHA) {
		return PullDoc{}, false
	}
	state, ok := canonicalState(*doc.State, *doc.Merged)
	if !ok {
		return PullDoc{}, false
	}
	pull := PullDoc{State: state, Draft: *doc.Draft, Mergeable: doc.Mergeable, Body: doc.Body, Head: doc.Head.SHA}
	if doc.User != nil {
		pull.Author = doc.User.Login
	}
	return pull, true
}

// canonicalState folds Forgejo's open/closed and merged flag onto the words the
// verbs share. A merged pull is closed on the host, so the flag wins.
func canonicalState(state string, merged bool) (string, bool) {
	switch {
	case merged:
		return StateMerged, true
	case state == "open":
		return StateOpen, true
	case state == "closed":
		return StateClosed, true
	}
	return "", false
}

// The hex lengths of a full commit id in the two object formats.
const (
	sha1Hex   = 40
	sha256Hex = 64
)

// WholeSHA reports whether s is a full commit id: 40 hex for SHA-1, 64 for
// SHA-256 repositories. A value spliced into a URL must pass it.
func WholeSHA(s string) bool {
	if len(s) != sha1Hex && len(s) != sha256Hex {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' && r < 'a' || r > 'f' {
			return false
		}
	}
	return true
}

// Status is one commit status: the context that reported it and its state.
type Status struct {
	Context string `json:"context"`
	State   string `json:"status"`
}

// StatusPageURL is one page of the combined status of a commit, counted from 1.
// The commit must be a whole id: it is spliced into the path.
func StatusPageURL(base, sha string, page int) (string, bool) {
	if !WholeSHA(sha) {
		return "", false
	}
	return fmt.Sprintf("%s/commits/%s/status?limit=%d&page=%d", RepoURL(base), sha, PageSize, page), true
}

type statusListError string

func (e statusListError) Error() string { return string(e) }

const (
	errStatusShape = statusListError("answer is not a combined status")
	errStatusTotal = statusListError("answered fewer statuses than its X-Total-Count names")
)

// WalkStatuses reads the combined status of a commit page by page and returns
// every status. read returns one `curl -i` answer. Forgejo answers `{}` with no
// total header for a commit that has no status at all, which is an empty list;
// any other answer must name its total, and a walk that ends short of it is an
// error, never a smaller list.
func WalkStatuses(read func(page int) (string, error)) ([]Status, error) {
	want := 0
	pages, _, err := walkPages(read, func(raw string) (total, rows int, body string, err error) {
		total, rows, body, err = parseStatusPage(raw)
		want = max(want, total)
		return total, rows, body, err
	})
	if err != nil {
		return nil, jq.Sealed("combined status read", err)
	}
	var out []Status
	for _, page := range pages {
		rows, _, ok := decodeStatuses(page)
		if !ok {
			return nil, errStatusShape
		}
		out = append(out, rows...)
	}
	if len(out) != want {
		return nil, errStatusTotal
	}
	return out, nil
}

// parseStatusPage reads one answer: its total and its rows. An answer with no
// statuses and no total is the host's empty one.
func parseStatusPage(raw string) (total, rows int, body string, err error) {
	head, body := curlauth.FinalResponse(raw)
	fields := strings.Fields(head)
	if len(fields) < 2 || !strings.HasPrefix(fields[1], "2") {
		return 0, 0, "", errStatusShape
	}
	list, claimed, ok := decodeStatuses(body)
	if !ok {
		return 0, 0, "", errStatusShape
	}
	total, counted := totalCount(head)
	if !counted {
		return 0, 0, body, noTotalIsEmpty(len(list), claimed)
	}
	if total < len(list) {
		return 0, 0, "", errStatusShape
	}
	return total, len(list), body, nil
}

// noTotalIsEmpty reports whether an answer with no total header is the host's
// empty one: no row, and no count in the body that says there should have
// been one. Anything else with no total cannot be trusted to be whole.
func noTotalIsEmpty(rows, claimed int) error {
	if rows > 0 || claimed != 0 {
		return errReviewCount
	}
	return nil
}

// decodeStatuses reads the statuses of one answer and the row count the body
// claims for itself. An object with no statuses is the empty answer; anything
// that is not an object (`null`, a list) and a status with no context or state
// are unreadable.
func decodeStatuses(body string) (rows []Status, claimed int, ok bool) {
	var doc *struct {
		Statuses   []Status `json:"statuses"`
		TotalCount int      `json:"total_count"`
	}
	if json.Unmarshal([]byte(body), &doc) != nil || doc == nil {
		return nil, 0, false
	}
	for _, status := range doc.Statuses {
		if status.Context == "" || status.State == "" {
			return nil, 0, false
		}
	}
	return doc.Statuses, doc.TotalCount, true
}

// CheckVerdict classifies one commit status state as terminal, passed, known.
// A state outside the ones Forgejo defines is unknown, so a new one can never
// read as a pass. warning is a failing state: it is not a success.
func CheckVerdict(state string) (terminal, passed, known bool) {
	switch state {
	case StatusPending:
		return false, false, true
	case StatusSuccess, StatusSkipped:
		return true, true, true
	case "failure", "error", "warning":
		return true, false, true
	}
	return false, false, false
}

// Failing reports whether a status state is one that did not pass.
func Failing(state string) bool {
	terminal, passed, known := CheckVerdict(state)
	return known && terminal && !passed
}

// Reaction is one reaction on a comment: who reacted and with what.
type Reaction struct {
	Login   string
	Content string
}

// DecodeReactions reads one reaction list. The host answers `null` for a
// comment nobody reacted to, which is an empty list; a row with no content or
// no user is unreadable, and so is anything that is not a list.
func DecodeReactions(raw string) ([]Reaction, bool) {
	var rows []struct {
		User *struct {
			Login string `json:"login"`
		} `json:"user"`
		Content string `json:"content"`
	}
	if json.Unmarshal([]byte(raw), &rows) != nil {
		return nil, false
	}
	out := make([]Reaction, 0, len(rows))
	for _, row := range rows {
		if row.User == nil || row.User.Login == "" || row.Content == "" {
			return nil, false
		}
		out = append(out, Reaction{Login: row.User.Login, Content: row.Content})
	}
	return slices.Clip(out), true
}

// DecodeCompareFiles reads the changed paths of one compare answer. An answer
// with no file list is no answer, never an empty change.
func DecodeCompareFiles(raw string) ([]string, bool) {
	var doc struct {
		Files *[]struct {
			Filename string `json:"filename"`
		} `json:"files"`
	}
	if json.Unmarshal([]byte(raw), &doc) != nil || doc.Files == nil {
		return nil, false
	}
	out := make([]string, 0, len(*doc.Files))
	for _, file := range *doc.Files {
		if file.Filename == "" {
			return nil, false
		}
		out = append(out, file.Filename)
	}
	return out, true
}

// CompareURL is the compare of two whole commits. Only commit ids reach it.
func CompareURL(base, from, to string) (string, bool) {
	if !WholeSHA(from) || !WholeSHA(to) {
		return "", false
	}
	return RepoURL(base) + "/compare/" + from + "..." + to, true
}
