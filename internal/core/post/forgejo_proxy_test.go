package postcore

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// forgejoTunnel is what curl prints first when it reaches the host through an
// HTTPS proxy: the proxy's own answer, before the host's.
const forgejoTunnel = "HTTP/1.1 200 Connection established\r\n\r\n"

// TestForgejoWritesReadTheHostsStatusBehindAProxy pins that a tunnel answer is
// never taken for the host's: a proxied 403 refuses on both write paths, and a
// direct or a proxied 200 succeeds.
func TestForgejoWritesReadTheHostsStatusBehindAProxy(t *testing.T) {
	t.Parallel()
	review := forgejoReviewBody("COMMENT")
	for _, tc := range []struct {
		name, answer string
		refused      bool
	}{
		{name: "direct 200", answer: forgejoAnswer("200 OK", review)},
		{name: "proxied 200", answer: forgejoTunnel + forgejoAnswer("200 OK", review)},
		{name: "proxied 403", answer: forgejoTunnel + forgejoAnswer("403 Forbidden", `{"message":"nope"}`), refused: true},
		{name: "proxied 100 then 403", answer: forgejoTunnel + "HTTP/1.1 100 Continue\r\n\r\n" +
			forgejoAnswer("403 Forbidden", `{"message":"nope"}`), refused: true},
	} {
		attempt := forgejoPost(t, forgejoCommander(t, tc.answer), forgejoPostDir(t), forgejoPayload(eventComment, ""))
		if attempt.ok == tc.refused {
			t.Errorf("review write %s: ok = %v, want refused=%v (%q)", tc.name, attempt.ok, tc.refused, attempt.message)
		}
	}
}

// TestForgejoSummaryWriteReadsTheHostsStatusBehindAProxy is the same pin for
// the summary comment write.
func TestForgejoSummaryWriteReadsTheHostsStatusBehindAProxy(t *testing.T) {
	t.Parallel()
	comment := `{"id":5,"body":"x","html_url":"https://forgejo.invalid/acme/app/pulls/7#issuecomment-5"}`
	for _, tc := range []struct {
		name, answer string
		refused      bool
	}{
		{name: "direct 201", answer: forgejoAnswer("201 Created", comment)},
		{name: "proxied 201", answer: forgejoTunnel + forgejoAnswer("201 Created", comment)},
		{name: "proxied 403", answer: forgejoTunnel + forgejoAnswer("403 Forbidden", `{"message":"nope"}`), refused: true},
	} {
		cmdr := forgejoCommander(t, tc.answer)
		cmdr.out[forgejoSummaryCreateRoute] = scriptResult{stdout: tc.answer}
		_, err := forgejoHost{}.createSummaryComment(context.Background(), cmdr, forgejoEnv(), "acme/app", "7", "summary")
		if (err != nil) != tc.refused {
			t.Errorf("summary write %s: err = %v, want refused=%v", tc.name, err, tc.refused)
		}
	}
}

// forgejoSummaryCreateRoute is the argv of the summary comment create.
const forgejoSummaryCreateRoute = "curl\x00--config\x00" + configPlaceholder + "\x00-sS\x00-i\x00" +
	"-H\x00Content-Type: application/json\x00-X\x00POST\x00--data-binary\x00@-\x00" +
	"https://forgejo.invalid/api/v1/repos/acme/app/issues/7/comments"

// TestForgejoSummaryListIsOneRead pins that the issue-comment list is read
// once: the host takes no page or limit and answers every comment, so a list
// past one page's size comes back whole from one call.
func TestForgejoSummaryListIsOneRead(t *testing.T) {
	t.Parallel()
	var items []string
	for i := range 120 {
		items = append(items, fmt.Sprintf(`{"id":%d,"user":{"login":"mate"},"body":"c%d"}`, i+1, i))
	}
	route := forgejoReadPrefix + "https://forgejo.invalid/api/v1/repos/acme/app/issues/7/comments"
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{route: {stdout: "[" + strings.Join(items, ",") + "]"}}}
	got, err := forgejoHost{}.listSummaryComments(context.Background(), cmdr, forgejoEnv(), "acme/app", "7")
	if err != nil || len(got) != 120 || len(cmdr.calls) != 1 {
		t.Fatalf("comments = %d, calls = %d, err = %v; want 120 from one call", len(got), len(cmdr.calls), err)
	}
	// The fake maps a paged route onto the bare one, so the read itself is
	// compared: no page or limit may reach the host.
	if key := routeKey(cmdr.calls[0]); key != route {
		t.Errorf("read %q, want the bare list %q", key, route)
	}
}
