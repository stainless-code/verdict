// Command addresscheck asks for every web address the README, the docs and
// their site, the installers, the schemas, the Procedure, the npm package and
// the binary print, and fails when one of ours is gone.
// It needs the network, so it runs as its own CI lane and never inside the
// unit tests or the evals.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/jq"
)

const cliPrefix = "addresscheck:"

const (
	exitOK     = 0
	exitBroken = 1
	exitUsage  = 2
)

// The patience of one address: five requests of up to 20 s each, with pauses
// of 3, 6, 12 and 24 s between them.
const (
	defaultTries   = 5
	defaultPause   = 3 * time.Second
	requestTimeout = 20 * time.Second
	runTimeout     = 8 * time.Minute
)

type options struct {
	root   string
	site   string
	list   bool
	strict bool
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	//nolint:forbidigo // main is the only os.Exit caller
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, err := parseArgs(args, stderr)
	if err != nil {
		return exitUsage
	}
	found, err := collect(ctx, opts.root)
	if err != nil {
		fmt.Fprintln(stderr, cliPrefix, err)
		return exitBroken
	}
	if opts.list {
		for _, addr := range found {
			fmt.Fprintf(stdout, "%s\t%s\n", addr.url, strings.Join(addr.places, " "))
		}
		return exitOK
	}
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	ask := newAsker(opts.root, defaultTries, defaultPause)
	ask.site = opts.site
	return report(stdout, stderr, ask.oursFirst(ctx, found), opts.strict)
}

func parseArgs(args []string, stderr io.Writer) (options, error) {
	var opts options
	flags := flag.NewFlagSet("addresscheck", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&opts.root, "root", ".", "the checkout to read")
	flags.StringVar(&opts.site, "site", "", "the built docs site: look its addresses up there and not on the web")
	flags.BoolVar(&opts.list, "list", false, "print the addresses and where they stand, and ask for none")
	flags.BoolVar(&opts.strict, "strict", false, "fail on every address without an answer, not only on one of ours that is gone")
	if err := flags.Parse(args); err != nil {
		return options{}, jq.Sealed("parse flags", err)
	}
	return opts, nil
}

// report prints one line per address that did not answer. One of ours that is
// gone always fails the run. Everything else fails it under strict alone: an
// outage, ours included, must not block a pull request here.
func report(stdout, stderr io.Writer, results []result, strict bool) int {
	code := exitOK
	for i := range results {
		res := &results[i]
		switch {
		case res.problem == "" && res.note != "":
			fmt.Fprintf(stdout, "unread: %s: %s\n", res.url, res.note)
		case res.problem == "":
		case strict || res.gone && ours(res.url):
			code = exitBroken
			fmt.Fprintf(stderr, "broken: %s: %s (printed by %s)\n", res.url, res.problem, strings.Join(res.places, ", "))
		default:
			fmt.Fprintf(stderr, "warning: %s: %s (printed by %s)\n", res.url, res.problem, strings.Join(res.places, ", "))
		}
	}
	fmt.Fprintf(stdout, "%s asked for %d addresses\n", cliPrefix, len(results))
	return code
}
