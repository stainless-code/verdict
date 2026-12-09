package fetchcore

import (
	"context"
	"strconv"
	"strings"
	"testing"
)

const bitbucketTestBase = "https://api.bitbucket.org/2.0/repositories/o/r/pullrequests/7"

func bitbucketSession(t *testing.T, out map[string]scriptResult) (*session, *scriptCommander, *[]string) {
	t.Helper()
	cmdr := &scriptCommander{t: t, out: out}
	s, warns := newTestSession(cmdr)
	s.env = map[string]string{"BITBUCKET_TOKEN": "tok"}
	return s, cmdr, warns
}

// TestBitbucketThreadFeedRefusesAnUnreadPage pins that a refresh never writes
// the pages it did get over a page it could not read.
func TestBitbucketThreadFeedRefusesAnUnreadPage(t *testing.T) {
	t.Parallel()
	next := bitbucketTestBase + "/comments?page=2"
	first := `{"values":[{"id":1,"inline":{"path":"a.go"},"content":{"raw":"x"}}],"next":"` + next + `"}`
	for name, second := range map[string]scriptResult{
		"failed":        {stderr: "curl: (22) 500", fail: true},
		"empty answer":  {},
		"no list":       {stdout: `{}`},
		"null list":     {stdout: `{"values":null}`},
		"null row":      {stdout: `{"values":[null]}`},
		"not a row":     {stdout: `{"values":[7]}`},
		"numeric next":  {stdout: `{"values":[],"next":7}`},
		"empty next":    {stdout: `{"values":[],"next":""}`},
		"not an object": {stdout: `[]`},
	} {
		s, _, _ := bitbucketSession(t, map[string]scriptResult{
			bitbucketCall(testBitbucketFirst): {stdout: first},
			bitbucketCall(next):               second,
		})
		if feed, _, err := bitbucketThreadFeed(context.Background(), s, "o/r", "7"); err == nil {
			t.Errorf("%s: the feed read %d thread(s) with no error", name, len(feed))
		}
	}
}

// TestBitbucketThreadFeedRefusesACutShortWalk pins that a walk the page cap or
// a repeated cursor ended is no feed: it would replace a whole one.
func TestBitbucketThreadFeedRefusesACutShortWalk(t *testing.T) {
	t.Parallel()
	page := func(next string) scriptResult {
		return scriptResult{stdout: `{"values":[{"id":1,"inline":{"path":"a.go"},"content":{"raw":"x"}}],"next":"` + next + `"}`}
	}
	at := func(n int) string { return bitbucketTestBase + "/comments?page=" + strconv.Itoa(n) }
	capped := map[string]scriptResult{bitbucketCall(testBitbucketFirst): page(at(2))}
	for n := 2; n <= providerMaxPages; n++ {
		capped[bitbucketCall(at(n))] = page(at(n + 1))
	}
	repeated := map[string]scriptResult{
		bitbucketCall(testBitbucketFirst): page(at(2)),
		bitbucketCall(at(2)):              page(testBitbucketFirst),
	}
	for name, routes := range map[string]map[string]scriptResult{"page cap": capped, "repeated cursor": repeated} {
		s, _, _ := bitbucketSession(t, routes)
		if feed, _, err := bitbucketThreadFeed(context.Background(), s, "o/r", "7"); err == nil {
			t.Errorf("%s: the feed read %d thread(s) with no error", name, len(feed))
		}
	}
}

func TestBitbucketThreadFeedRefusesABadTargetBeforeTheToken(t *testing.T) {
	t.Parallel()
	for _, target := range [][2]string{{"o/r/../../user", "7"}, {"o", "7"}, {"o/r", "7/../../user"}, {"o/r", "0"}} {
		s, cmdr, _ := bitbucketSession(t, map[string]scriptResult{})
		_, _, err := bitbucketThreadFeed(context.Background(), s, target[0], target[1])
		if err == nil || !strings.Contains(err.Error(), "bitbucket needs") || len(cmdr.calls) != 0 {
			t.Errorf("%v: err %v after %d call(s)", target, err, len(cmdr.calls))
		}
	}
}

// TestBitbucketCaptureNamesTheWholeHead pins the head a bundle records: the
// resolved id, or the abbreviation with a warning when it cannot be resolved.
func TestBitbucketCaptureNamesTheWholeHead(t *testing.T) {
	t.Parallel()
	const short = "0123456789ab"
	whole := short + strings.Repeat("c", 28)
	commit := "curl\x00--config\x00-\x00-sf\x00https://api.bitbucket.org/2.0/repositories/o/r/commit/" + short
	meta := `{"state":"OPEN","source":{"commit":{"hash":"` + short + `"}}}`
	for _, tc := range []struct {
		name, want string
		answer     scriptResult
		warned     int
	}{
		{name: "resolved", want: whole, answer: scriptResult{stdout: `{"hash":"` + whole + `"}`}},
		{name: "refused", want: short, answer: scriptResult{stderr: "curl: (22) 404", fail: true}, warned: 1},
		{name: "another commit", want: short, answer: scriptResult{stdout: `{"hash":"` + strings.Repeat("d", 40) + `"}`}, warned: 1},
	} {
		s, _, warns := bitbucketSession(t, map[string]scriptResult{commit: tc.answer})
		head, ref := bitbucketCapturedHead(context.Background(), s, bitbucketBearer(t), bitbucketTestBase, meta)
		if ref != nil || head != tc.want || len(*warns) != tc.warned {
			t.Errorf("%s: head %q, refusal %v, warnings %q", tc.name, head, ref, *warns)
		}
	}
}

func TestBitbucketCaptureRefusesAnAnswerThatIsNoPullRequest(t *testing.T) {
	t.Parallel()
	for _, meta := range []string{
		``, `{}`, `[]`, `{"state":"OPEN"}`, `{"source":{"commit":{"hash":"0123456789ab"}}}`,
		`{"state":"OPEN","source":{"commit":null}}`,
	} {
		s, cmdr, _ := bitbucketSession(t, map[string]scriptResult{})
		_, ref := bitbucketCapturedHead(context.Background(), s, bitbucketBearer(t), bitbucketTestBase, meta)
		if ref == nil || ref.Code != CodeFetchFailed || len(cmdr.calls) != 0 {
			t.Errorf("%q: refusal %v after %d call(s)", meta, ref, len(cmdr.calls))
		}
	}
}
