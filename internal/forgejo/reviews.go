package forgejo

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

// ReviewPageLimit bounds one review walk.
const ReviewPageLimit = 100

type reviewListError string

func (e reviewListError) Error() string { return string(e) }

const (
	errReviewCount     = reviewListError("answered with no readable X-Total-Count header")
	errReviewPageLimit = reviewListError("needs more pages than the 100-page limit")
	errReviewList      = reviewListError("page is not a JSON array")
)

// WalkReviews reads review pages until the host's total leaves none unread and
// returns each page's JSON array. read returns one `curl -i` answer.
// uncountable marks a list with no end to trust, which no partial read may
// stand in for, as opposed to a read that failed.
//
// Forgejo pages in its database and only then drops other users' drafts, so a
// short or empty page proves nothing. It may also cap a page below the limit
// asked for. A page holds at least as many rows as the largest one seen, so
// total divided by that is never fewer pages than there are.
func WalkReviews(read func(page int) (string, error)) (pages []string, uncountable bool, err error) {
	size, total := 1, 0
	for page := 1; page <= ReviewPageLimit; page++ {
		raw, err := read(page)
		if err != nil {
			return pages, false, err
		}
		count, rows, body, err := parseReviewPage(raw)
		if err != nil {
			return pages, errors.Is(err, errReviewCount), err
		}
		pages = append(pages, body)
		size, total = max(size, rows), max(total, count)
		if page*size >= total {
			return pages, false, nil
		}
	}
	return pages, true, errReviewPageLimit
}

func parseReviewPage(raw string) (total, rows int, body string, err error) {
	total, body, ok := reviewPage(raw)
	if !ok {
		return 0, 0, "", errReviewCount
	}
	var list []json.RawMessage
	if json.Unmarshal([]byte(body), &list) != nil || list == nil {
		return 0, 0, "", errReviewList
	}
	return total, len(list), body, nil
}

// reviewPage reads the total and body of one successful `curl -i` answer. A
// proxy or interim response may come first, so the last header block is read.
func reviewPage(raw string) (total int, body string, ok bool) {
	head, body := "", raw
	for strings.HasPrefix(body, "HTTP/") {
		head, body = cutHead(body)
	}
	status := strings.Fields(head)
	if len(status) < 2 || !strings.HasPrefix(status[1], "2") {
		return 0, "", false
	}
	total, ok = totalCount(head)
	return total, body, ok
}

// cutHead splits at the first blank line, CRLF or bare.
func cutHead(text string) (head, rest string) {
	head, rest, _ = strings.Cut(text, "\r\n\r\n")
	if bare, after, found := strings.Cut(text, "\n\n"); found && len(bare) < len(head) {
		return bare, after
	}
	return head, rest
}

func totalCount(head string) (total int, ok bool) {
	for line := range strings.Lines(head) {
		name, value, _ := strings.Cut(line, ":")
		if !strings.EqualFold(name, "X-Total-Count") {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || n < 0 || (ok && n != total) {
			return 0, false
		}
		total, ok = n, true
	}
	return total, ok
}
