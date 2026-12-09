// Package forgejo is the Forgejo wire contract both verbs share. Forgejo
// ships no CLI, so every read and write is one authenticated `curl` against
// `$FORGEJO_HOST/api/v1`. The environment gate, the endpoint URLs, and the
// payload fields live here once, so fetch and post cannot disagree about how
// a host is addressed or how a review reads back.
package forgejo

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/curlauth"
	"github.com/stainless-code/verdict/internal/jq"
)

// Environment names the two variables every Forgejo call needs.
const (
	EnvHost = "FORGEJO_HOST"
	// EnvToken is the variable carrying the API token. G101 reads the name as a
	// credential; the constant is a variable name, never a secret.
	EnvToken = "FORGEJO_TOKEN" //nolint:gosec // variable name, not a credential
)

const apiPrefix = "/api/v1"

// CodeAuthMissing is the refusal code for an unset host or token. It is the
// code fetch already returns for the same two variables, so one operator
// story spans both verbs.
const CodeAuthMissing = "auth-missing"

// PageSize is the page every list read requests: the Forgejo maximum, which
// fetch's review walk and post's read-back both use, so the two verbs walk one
// window.
const PageSize = 50

// Endpoint suffixes under the pull-scoped API base.
const (
	ReviewsPath = "/reviews"
	FilesPath   = "/files"
	DiffSuffix  = ".diff"
)

// Review states Forgejo records. PENDING is the unsubmitted draft nobody else
// sees, which is why post never reads one as a posted review.
const (
	StatePending = "PENDING"
)

// Review events a Forgejo review write carries. Forgejo spells the approval
// APPROVED, where verdict's own payload event is APPROVE.
const (
	EventComment        = "COMMENT"
	EventRequestChanges = "REQUEST_CHANGES"
	EventApproved       = "APPROVED"
)

// APIBase gates the environment and returns the curl credential plus the
// authenticated API root. Both messages name the variable to set, and the
// refusal fires before any call is spawned.
func APIBase(env map[string]string) (auth curlauth.Credential, api string, err *core.RefusalError) {
	host := env[EnvHost]
	token := env[EnvToken]
	if host == "" {
		return curlauth.Credential{}, "", &core.RefusalError{
			Code:    CodeAuthMissing,
			Message: "forgejo needs FORGEJO_HOST=https://host and FORGEJO_TOKEN set",
		}
	}
	if token == "" {
		return curlauth.Credential{}, "", &core.RefusalError{
			Code:    CodeAuthMissing,
			Message: "forgejo needs FORGEJO_TOKEN set (app token with repo read)",
		}
	}
	auth, cerr := curlauth.Header("Authorization", "token "+token)
	if cerr != nil {
		return curlauth.Credential{}, "", &core.RefusalError{
			Code:    CodeAuthMissing,
			Message: "FORGEJO_TOKEN carries a line break — refusing to build a curl config",
		}
	}
	return auth, host + apiPrefix, nil
}

// Resolve gates the environment and returns the pull-scoped API base the read
// and write paths share.
func Resolve(env map[string]string, repo, pr string) (auth curlauth.Credential, base string, err *core.RefusalError) {
	auth, api, ref := APIBase(env)
	if ref != nil {
		return curlauth.Credential{}, "", ref
	}
	return auth, api + "/repos/" + repo + "/pulls/" + pr, nil
}

// Auth gates the environment alone, for a caller that has not resolved a
// position yet.
func Auth(env map[string]string) *core.RefusalError {
	_, _, ref := APIBase(env)
	return ref
}

// ReviewPageURL is one page of the review list, counted from 1.
func ReviewPageURL(base string, page int) string {
	return fmt.Sprintf("%s%s?limit=%d&page=%d", base, ReviewsPath, PageSize, page)
}

// CommentsURL is the comment list of one review.
func CommentsURL(base, id string) string {
	return base + ReviewsPath + "/" + id + "/comments"
}

// UserURL is the authenticated-user read, derived from the pull-scoped base so
// a caller resolves the host once.
func UserURL(base string) string {
	host, _, ok := strings.Cut(base, "/repos/")
	if !ok {
		return ""
	}
	return host + "/user"
}

// Review is one pull-review row: what post reads back from the list and from
// an accepted write.
type Review struct {
	State       string `json:"state"`
	Body        string `json:"body"`
	CommitID    string `json:"commit_id"`
	SubmittedAt string `json:"submitted_at"`
	HTMLURL     string `json:"html_url"`
	User        User   `json:"user"`
	ID          int    `json:"id"`
}

// User is the login a review attributes to its author.
type User struct {
	Login string `json:"login"`
}

// Pull is the slice of the PR read both verbs need: the commit the pull
// currently points at, in the same `head.sha` shape fetch records.
type Pull struct {
	Head struct {
		SHA string `json:"sha"`
	} `json:"head"`
}

// DecodePull decodes one PR read; a malformed payload reads as the empty pull,
// which the drift check treats as an unreadable live head.
func DecodePull(raw string) Pull {
	var pull Pull
	_ = json.Unmarshal([]byte(raw), &pull) //nolint:errcheck // the empty Pull is the unreadable answer
	return pull
}

// DecodeReviews decodes one review-list page.
func DecodeReviews(raw string) ([]Review, bool) {
	var reviews []Review
	if err := json.Unmarshal([]byte(raw), &reviews); err != nil {
		return nil, false
	}
	return reviews, true
}

// DecodeReview decodes one created review.
func DecodeReview(raw string) (Review, bool) {
	var review Review
	if err := json.Unmarshal([]byte(raw), &review); err != nil {
		return Review{}, false
	}
	return review, true
}

// DecodeUser decodes the authenticated-user read.
func DecodeUser(raw string) (User, bool) {
	var user User
	if err := json.Unmarshal([]byte(raw), &user); err != nil {
		return User{}, false
	}
	return user, true
}

// DecodeComments decodes one review-comment page as maps, the shape threads
// maps and Resolved reads.
func DecodeComments(raw string) ([]map[string]any, bool) {
	var comments []map[string]any
	if err := json.Unmarshal([]byte(raw), &comments); err != nil || comments == nil {
		return nil, false
	}
	return comments, true
}

// Resolved reports whether a comment carries a resolver. Forgejo sets it on a
// conversation's first comment only, so ask it of that comment: a missing or
// null resolver is an open thread.
func Resolved(comment map[string]any) bool {
	return comment["resolver"] != nil
}

type conversationKey struct {
	review, path   string
	line, original int
}

// Conversations groups review comments as Forgejo shows them: one review's
// comments on one line, oldest first. A comment naming no review, path, or
// line stands alone, so it is never hidden under another's resolution.
func Conversations(comments []map[string]any) [][]map[string]any {
	index := map[conversationKey]int{}
	var out [][]map[string]any
	for _, comment := range comments {
		key, placed := conversationOf(comment)
		if i, seen := index[key]; placed && seen {
			out[i] = append(out[i], comment)
			continue
		}
		if placed {
			index[key] = len(out)
		}
		out = append(out, []map[string]any{comment})
	}
	for _, conversation := range out {
		slices.SortStableFunc(conversation, olderComment)
	}
	return out
}

// conversationOf reads the place a comment hangs on, reporting whether it
// names enough of one to be grouped.
func conversationOf(comment map[string]any) (conversationKey, bool) {
	review := comment["pull_request_review_id"]
	key := conversationKey{review: jq.Interp(review), path: jq.StrOf(comment["path"])}
	key.line, _ = jq.IntOf(comment["position"])
	key.original, _ = jq.IntOf(comment["original_position"])
	return key, review != nil && key.path != "" && max(key.line, key.original) > 0
}

func olderComment(a, b map[string]any) int {
	// An unreadable time compares as the zero time, which leaves the id to order.
	at, _ := time.Parse(time.RFC3339, jq.StrOf(a["created_at"])) //nolint:errcheck // see above
	bt, _ := time.Parse(time.RFC3339, jq.StrOf(b["created_at"])) //nolint:errcheck // see above
	aid, _ := jq.IntOf(a["id"])
	bid, _ := jq.IntOf(b["id"])
	return cmp.Or(at.Compare(bt), cmp.Compare(aid, bid))
}
