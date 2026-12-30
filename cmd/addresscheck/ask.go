package main

import (
	"context"
	"fmt"
	"net/http"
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
}

type asker struct {
	client *http.Client
	root   string
	tries  int
	pause  time.Duration
}

func newAsker(root string, tries int, pause time.Duration) *asker {
	return &asker{client: &http.Client{Timeout: requestTimeout}, root: root, tries: tries, pause: pause}
}

func ours(url string) bool {
	return url == ownSite || strings.HasPrefix(url, ownSite+"/") ||
		strings.HasPrefix(url, ownGitHub) || strings.HasPrefix(url, ownRaw)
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
			return result{address: addr, problem: a.missingFile(rel)}
		}
	}
	return a.patiently(ctx, addr)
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
	res := result{address: addr}
	pause := a.pause
	for try := 1; ; try++ {
		res.problem, res.note = a.request(ctx, addr.url)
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

func (a *asker) request(ctx context.Context, url string) (problem, note string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return err.Error(), ""
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := a.client.Do(req)
	if err != nil {
		return err.Error(), ""
	}
	if err := resp.Body.Close(); err != nil {
		return err.Error(), ""
	}
	switch {
	case resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices:
		return "", ""
	case refusesRobots(resp.StatusCode) && !ours(url):
		return "", fmt.Sprintf("answers a script with HTTP %d, so open it by hand", resp.StatusCode)
	}
	return fmt.Sprintf("HTTP %d", resp.StatusCode), ""
}

// refusesRobots tells a site that turns scripts away, as npmjs.com does, from
// an address that is gone.
func refusesRobots(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusTooManyRequests
}
