package demo

import "testing"

func TestPlainShowsWhatAPersonCanRead(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ body, want string }{
		"comments": {"one\n<!--\nReview metadata.\n- Mode: Review\n-->\n\ntwo <!-- x --> three\n", "one\n\ntwo  three"},
		"footer":   {"text\n\n---\n\n<!-- verdict-footer -->\n> <a href=\"x\"><img src=\"y\"></a> Reviewed\n", "text"},
		"a diagram alone in a fold": {
			"text\n\n<details>\n<summary>Change topology</summary>\n\n```mermaid\nflowchart TD\n```\n\n</details>\n\nend\n", "text\n\nend",
		},
		"a fold with text": {"<details>\n<summary>Moved</summary>\n\n- <b>one</b>\n\n</details>\n", "Moved\n\n- one"},
		"code stays":       {"see `<a>`:\n```go\nvar x List<b> // <!-- -->\n```\n", "see `<a>`:\n```go\nvar x List<b> // <!-- -->\n```"},
		"no tag of HTML":   {"Map<String, List<Integer>> is wrong\n", "Map<String, List<Integer>> is wrong"},
		"counts": {
			"> Basis: 0 reproduced · 2 ran · 0 walked · 0 pointed · 1 said · 0 rules cited\n",
			"> Basis: 2 ran · 1 said (the agent's word alone)",
		},
		"a comment in code":   {"1. never closes `<!--` here\n2. and `` `<!-- x -->` ``\n", "1. never closes `<!--` here\n2. and `` `<!-- x -->` ``"},
		"empty lines in code": {"a\n\n\n<!-- x -->\n\nb\n```\nx\n\n\n\ny\n```\n", "a\n\nb\n```\nx\n\n\n\ny\n```"},
		"an escaped backtick": {
			"1. Escape \\` first, since `<!--` opens a comment.\n2. more\n", "1. Escape \\` first, since `<!--` opens a comment.\n2. more",
		},
		"the footer's mark in code": {
			"1. prints `<!-- verdict-footer -->` twice\n```\n<!-- verdict-footer -->\n```\n2. more\n\n---\n\n<!-- verdict-footer -->\n> by\n",
			"1. prints `<!-- verdict-footer -->` twice\n```\n<!-- verdict-footer -->\n```\n2. more",
		},
		"no command for a CI runner": {"<b></b>::add-mask::x\n```\n  ::error::y\n```\n", "| ::add-mask::x\n```\n|   ::error::y\n```"},
		"no counts":                  {"a\n> Basis: 0 reproduced · 0 said\nb\n", "a\nb"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := plain(tc.body); got != tc.want {
				t.Errorf("plain = %q\nwant    %q", got, tc.want)
			}
		})
	}
}
