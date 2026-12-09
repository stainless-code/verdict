package bitbucket

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/jq"
)

// pullsSegment separates the repository from the pull request in a pull base.
const pullsSegment = "/pullrequests/"

// A Bitbucket commit id is whole at 40 hex digits; its schema allows an
// abbreviation no shorter than 7.
const (
	wholeHashLen = 40
	shortHashLen = 7
)

// ErrHeadUnknown is a head that could not be named in full.
var ErrHeadUnknown = jq.NewErr("the head commit hash could not be resolved to its full form")

// PageRows splits one decoded list page into its rows and the next URL. The
// last page names none, which is not the same as naming one that cannot be
// read, and a row that is not an object is not a row.
func PageRows(page map[string]any) (rows []any, next string, ok bool) {
	rows, listed := page["values"].([]any)
	if !listed {
		return nil, "", false
	}
	for _, row := range rows {
		if !isObject(row) {
			return nil, "", false
		}
	}
	value, present := page["next"]
	if !present || value == nil {
		return rows, "", true
	}
	next, ok = value.(string)
	return rows, next, ok && next != ""
}

// DecodePage reads one list page as maps, the shape the live reads consume.
func DecodePage(raw string) (rows []map[string]any, next string, ok bool) {
	var page map[string]any
	if err := json.Unmarshal([]byte(raw), &page); err != nil {
		return nil, "", false
	}
	values, next, ok := PageRows(page)
	if !ok {
		return nil, "", false
	}
	rows = make([]map[string]any, 0, len(values))
	for _, value := range values {
		row, ok := value.(map[string]any)
		if !ok {
			return nil, "", false
		}
		rows = append(rows, row)
	}
	return rows, next, true
}

// Resolution reads a comment's thread state. An object that names its type
// says resolved and no member says open; anything else, an empty object
// included, says neither, which must never read as resolved.
func Resolution(m map[string]any) (resolved, unreadable bool) {
	value := m["resolution"]
	if value == nil {
		return false, false
	}
	resolved = namesItsType(value)
	return resolved, !resolved
}

// namesItsType reports an object carrying the `type` every Bitbucket object
// states.
func namesItsType(v any) bool {
	var kind any
	switch object := v.(type) {
	case map[string]any:
		kind = object["type"]
	case *jq.Obj:
		kind, _ = object.Get("type")
	}
	text, ok := kind.(string)
	return ok && text != ""
}

func isObject(v any) bool {
	switch v.(type) {
	case map[string]any, *jq.Obj:
		return true
	default:
		return false
	}
}

// WholeHash reports a full commit id.
func WholeHash(s string) bool { return len(s) == wholeHashLen && hexDigits(s) }

// CommitHash reports a commit id or an abbreviation of one: the only values
// that may be spliced into a commit or diffstat URL.
func CommitHash(s string) bool {
	return len(s) >= shortHashLen && len(s) <= wholeHashLen && hexDigits(s)
}

func hexDigits(s string) bool {
	return strings.Trim(s, "0123456789abcdef") == ""
}

// RepoBase is the repository root of a pull base. The pull segment is the last
// one: Resolve ends every base with it, and a workspace or repository may be
// named `pullrequests` itself.
func RepoBase(base string) string {
	if repo, _, found := strings.CutLast(base, pullsSegment); found {
		return repo
	}
	return base
}

// HeadHash names a pull request's head in full. Bitbucket abbreviates it, and
// an abbreviation is never compared, because a colliding prefix can be ground:
// it is resolved through the commit read, or the head is unknown.
func HeadHash(base, hash string, read func(url string) (string, error)) (string, error) {
	if WholeHash(hash) {
		return hash, nil
	}
	if !CommitHash(hash) {
		return "", ErrHeadUnknown
	}
	raw, err := read(RepoBase(base) + "/commit/" + hash)
	if err != nil {
		return "", ErrHeadUnknown
	}
	var commit struct {
		Hash string `json:"hash"`
	}
	if json.Unmarshal([]byte(raw), &commit) != nil || !WholeHash(commit.Hash) || !strings.HasPrefix(commit.Hash, hash) {
		return "", ErrHeadUnknown
	}
	return commit.Hash, nil
}

// ThreadID reads a comment id a write may splice into a URL or a body.
func ThreadID(id string) (int, bool) {
	n, err := strconv.Atoi(id)
	return n, err == nil && n > 0 && strconv.Itoa(n) == id
}

// Pull request states in the vocabulary every host's live read shares.
const (
	StateOpen   = "OPEN"
	StateMerged = "MERGED"
	StateClosed = "CLOSED"
)

// PullState folds a pull request's state onto that vocabulary: a declined or
// superseded one is closed. A state the host did not give, or one outside its
// schema, is no state.
func PullState(doc map[string]any) (string, bool) {
	switch doc["state"] {
	case "OPEN":
		return StateOpen, true
	case "MERGED":
		return StateMerged, true
	case "DECLINED", "SUPERSEDED":
		return StateClosed, true
	default:
		return "", false
	}
}
