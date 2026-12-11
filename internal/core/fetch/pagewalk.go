package fetchcore

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

const (
	providerMaxPages    = 10
	forgejoPageSize     = 50
	gitlabNotePageSize  = 100
	azureChangePageSize = 1000
)

func pageWalk(
	ctx context.Context, first string, maxPages int,
	fetch func(context.Context, string) ([]any, string, error),
) (items []any, truncated bool, pages int, err error) {
	seen := make(map[string]bool, maxPages)
	for cursor := first; cursor != ""; {
		if seen[cursor] || len(seen) == maxPages {
			return items, true, pages, nil
		}
		seen[cursor] = true
		pages++
		page, next, ferr := fetch(ctx, cursor)
		if ferr != nil {
			return items, true, pages, ferr
		}
		items = append(items, page...)
		cursor = next
	}
	return items, false, pages, nil
}

type indexPager struct {
	fetch    func(context.Context, int) (string, error)
	rawFirst string
	pageSize int
}

func indexPageWalk(
	ctx context.Context, pageSize int, fetch func(context.Context, int) (string, error),
) (body string, truncated bool, err error) {
	p := &indexPager{pageSize: pageSize, fetch: fetch}
	items, truncated, pages, werr := pageWalk(ctx, "1", providerMaxPages, p.page)
	if pages == 1 && werr == nil && !truncated {
		return p.rawFirst, false, nil
	}
	if items == nil {
		items = []any{}
	}
	return jq.Pretty(items), truncated, werr
}

func (p *indexPager) page(ctx context.Context, cursor string) ([]any, string, error) {
	page, ok := cursorPage(cursor)
	if !ok {
		return nil, "", internalErrorf("bad page cursor %q", cursor)
	}
	raw, ferr := p.fetch(ctx, page)
	if ferr != nil {
		return nil, "", ferr
	}
	if page == 1 {
		p.rawFirst = raw
	}
	list, derr := jsonArray(raw)
	if derr != nil {
		return nil, "", internalErrorf("page unreadable: %v", derr)
	}
	if len(list) < p.pageSize {
		return list, "", nil
	}
	return list, strconv.Itoa(page + 1), nil
}

func cursorPage(cursor string) (int, bool) {
	page, err := strconv.Atoi(cursor)
	if err != nil {
		return 0, false
	}
	return page, true
}

func warnPaging(r *session, provider, what string, err error, truncated bool) {
	switch {
	case err != nil:
		r.Warn(provider + " " + what + " paging stopped on a failed page (" +
			headBytes(err.Error(), numExcerptShort) + ") — the list may be incomplete")
	case truncated:
		r.Warn(fmt.Sprintf("%s %s paging hit the %d-page cap — the list may be incomplete",
			provider, what, providerMaxPages))
	}
}

func jsonArray(raw string) ([]any, error) {
	doc, err := jq.Decode([]byte(raw))
	if err != nil {
		return nil, internalErrorf("response is not JSON: %v", err)
	}
	list, ok := doc.([]any)
	if !ok {
		return nil, internalErrorf("response is not a JSON array")
	}
	return list, nil
}

func sameOrigin(base, raw string) bool {
	_, ok := resolveOnOrigin(base, raw)
	return ok
}

func resolveOnOrigin(base, raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	b, err := url.Parse(base)
	if err != nil || b.Scheme == "" || b.Host == "" {
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	u = b.ResolveReference(u)
	if !strings.EqualFold(u.Scheme, b.Scheme) || !strings.EqualFold(u.Host, b.Host) {
		return "", false
	}
	return u.String(), true
}

func offOriginRefusal(provider, raw string) *core.RefusalError {
	host := "an unknown host"
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		host = u.Host
	}
	return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf(
		"%s answered with a URL on another origin (%s); refusing to send credentials", provider, host)}
}
