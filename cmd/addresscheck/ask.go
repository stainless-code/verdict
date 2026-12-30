package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const askers = 8

const userAgent = "Mozilla/5.0 (compatible; addresscheck)"

const (
	ownSite   = "https://stainless-code.com"
	ownGitHub = "https://github.com/stainless-code/"
	ownRaw    = "https://raw.githubusercontent.com/stainless-code/"
	ownDocs   = ownSite + "/verdict"
)

// ownMain prefixes the addresses that name a file on this repository's main
// branch. They are read from the checkout, so a pull request may add a page
// and the link to it together.
var ownMain = []string{
	ownGitHub + "verdict/blob/main/",
	ownGitHub + "verdict/tree/main/",
	ownRaw + "verdict/main/",
}

type result struct {
	problem string
	note    string
	address
	// gone tells an address that leads nowhere from a site in trouble.
	gone bool
}

type asker struct {
	client *http.Client
	root   string
	// site is the built docs site. Without one, its addresses are asked for.
	site  string
	tries int
	pause time.Duration
}

func newAsker(root string, tries int, pause time.Duration) *asker {
	return &asker{client: &http.Client{Timeout: requestTimeout}, root: root, tries: tries, pause: pause}
}

func ours(address string) bool {
	return address == ownSite || strings.HasPrefix(address, ownSite+"/") ||
		strings.HasPrefix(address, ownGitHub) || strings.HasPrefix(address, ownRaw)
}

// oursFirst asks for our addresses before anyone else's, so a hanging site of
// another project cannot use up the time ours need.
func (a *asker) oursFirst(ctx context.Context, found []address) []result {
	var mine, theirs []address
	for _, addr := range found {
		if ours(addr.url) {
			mine = append(mine, addr)
		} else {
			theirs = append(theirs, addr)
		}
	}
	return append(a.all(ctx, mine), a.all(ctx, theirs)...)
}

// all asks for every address, a few at a time, and keeps their order.
func (a *asker) all(ctx context.Context, found []address) []result {
	results := make([]result, len(found))
	slots := make(chan struct{}, askers)
	var wg sync.WaitGroup
	for i := range found {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			results[i] = a.one(ctx, found[i])
		})
	}
	wg.Wait()
	return results
}

func (a *asker) one(ctx context.Context, addr address) result {
	for _, prefix := range ownMain {
		if rel, ok := strings.CutPrefix(addr.url, prefix); ok {
			rel, _, _ = strings.Cut(rel, "?")
			problem := a.missingFile(rel)
			return result{address: addr, problem: problem, gone: problem != ""}
		}
	}
	if page, ok := docsPage(addr.url); ok && a.site != "" {
		problem := a.missingPage(page)
		return result{address: addr, problem: problem, gone: problem != ""}
	}
	return a.patiently(ctx, addr)
}

// docsPage names the page of the docs site that an address leads to.
func docsPage(address string) (string, bool) {
	address, _, _ = strings.Cut(address, "?")
	page, ok := strings.CutPrefix(address, ownDocs)
	return page, ok && (page == "" || page[0] == '/')
}

func (a *asker) missingPage(page string) string {
	file := filepath.Join(a.site, filepath.FromSlash(page))
	for _, name := range []string{file, file + ".html", filepath.Join(file, "index.html")} {
		if info, err := os.Stat(name); err == nil && info.Mode().IsRegular() {
			return ""
		}
	}
	return "the built site has no page " + page
}

func (a *asker) missingFile(rel string) string {
	if _, err := os.Stat(filepath.Join(a.root, filepath.FromSlash(rel))); err != nil {
		return "this checkout has no " + rel
	}
	return ""
}

// patiently asks until the address answers, with a pause twice as long after
// every failure. A 404 is asked again as well: a release has no assets for the
// moment it takes to upload them.
func (a *asker) patiently(ctx context.Context, addr address) result {
	pause := a.pause
	for try := 1; ; try++ {
		res := a.request(ctx, addr)
		if res.problem == "" {
			return res
		}
		if try >= a.tries {
			res.problem += fmt.Sprintf(" after %d tries", try)
			return res
		}
		select {
		case <-ctx.Done():
			return res
		case <-time.After(pause):
		}
		pause *= 2
	}
}

func (a *asker) request(ctx context.Context, addr address) result {
	res := result{address: addr}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr.url, http.NoBody)
	if err != nil {
		res.problem = err.Error()
		return res
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := a.client.Do(req)
	if err != nil {
		if timedOut(err) && silentHosts[req.URL.Hostname()] {
			res.note = "leaves a script without an answer, so open it by hand"
			return res
		}
		res.problem = err.Error()
		return res
	}
	if err := resp.Body.Close(); err != nil {
		res.problem = err.Error()
		return res
	}
	res.judge(req.URL, resp)
	return res
}

func (r *result) judge(asked *url.URL, resp *http.Response) {
	status := resp.StatusCode
	switch {
	case status >= http.StatusOK && status < http.StatusMultipleChoices:
		if elsewhere(asked, resp.Request.URL) {
			r.problem, r.gone = "leads to "+resp.Request.URL.String()+" instead", true
		}
	case refusesRobots(status) && !ours(r.url):
		r.note = fmt.Sprintf("answers a script with HTTP %d, so open it by hand", status)
	default:
		r.problem = fmt.Sprintf("HTTP %d", status)
		r.gone = status == http.StatusNotFound || status == http.StatusGone
	}
}

// elsewhere tells a page that moved from one that is gone although something
// answers: a site sends the reader to its front page or to a section above. On
// our own site any other page counts, because we can print the right address.
func elsewhere(asked, got *url.URL) bool {
	from, to := pagePath(asked), pagePath(got)
	if from == to {
		return false
	}
	if to == "" || strings.HasPrefix(from, to+"/") {
		return true
	}
	return "https://"+asked.Host == ownSite && asked.Host == got.Host
}

func pagePath(address *url.URL) string {
	return strings.TrimSuffix(strings.Trim(address.Path, "/"), ".html")
}

// silentHosts let a request from GitHub's machines run into its time limit, and
// answer others at once. Any other failure of theirs counts.
var silentHosts = map[string]bool{
	"www.codebuddy.ai": true,
}

func timedOut(err error) bool {
	failed, ok := errors.AsType[net.Error](err)
	return ok && failed.Timeout()
}

// refusesRobots tells a site that turns scripts away, as npmjs.com does, from
// an address that is gone.
func refusesRobots(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusTooManyRequests
}
