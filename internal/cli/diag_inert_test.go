package cli

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestDiagnosticsAreInert(t *testing.T) {
	t.Parallel()
	const hostile = "cannot read /work/evil\x1b]52;c;cGF5bG9hZA==\x07dir\u009b2J\rx\tok"
	var diag bytes.Buffer
	r := &Runner{Out: &bytes.Buffer{}, Diag: &diag, Now: time.Now, Effective: Defaults()}
	r.Warn(hostile)
	r.Refuse(&RefusalError{Code: "bad-root", Message: hostile + "\nsecond line"})
	got := diag.String()
	if strings.ContainsAny(got, "\x1b\x07\u009b\r") {
		t.Fatalf("stderr carries a control byte:\n%q", got)
	}
	want := "warn: cannot read /work/evil ]52;c;cGF5bG9hZA== dir 2J x\tok\n" +
		"error: cannot read /work/evil ]52;c;cGF5bG9hZA== dir 2J x\tok\nsecond line\n"
	if !strings.HasPrefix(got, want) {
		t.Fatalf("stderr = %q, want it to start %q", got, want)
	}
}

func TestNewRunnerDiagStreamIsInert(t *testing.T) {
	t.Parallel()
	const hostile = "violated spec check: evil\x1b]52;c;cGF5bG9hZA==\x07\u009b2J\tend"
	const want = "violated spec check: evil ]52;c;cGF5bG9hZA==  2J\tend\n"
	var out, diag bytes.Buffer
	r := NewRunner("report", "acme/app", "7", &out, &diag, func(string) string { return "" })
	r.Effective = Defaults()
	fmt.Fprintln(r.Diag, hostile)
	r.JSONMode = true
	r.RouteHuman()
	fmt.Fprintln(r.Human, hostile)
	if got := diag.String(); got != want+want {
		t.Fatalf("stderr = %q, want both lines folded: %q", got, want+want)
	}
	diag.Reset()
	r.Effective.Color = "always"
	r.Warn("x\x1b[2Jy")
	if got := diag.String(); got != "\x1b[33mwarn: x [2Jy\x1b[0m\n" {
		t.Fatalf("colored warning = %q, want verdict's SGR kept and the message folded", got)
	}
}

func TestNewRunnerStdoutIsInertUnlessJSON(t *testing.T) {
	t.Parallel()
	const hostile = "1. [open] app/x\x1b]52;c;cGF5bG9hZA==\x07\u009b2J\ry.go:3\tok\n"
	var out, diag bytes.Buffer
	r := NewRunner("report", "acme/app", "7", &out, &diag, func(string) string { return "" })
	r.RouteHuman()
	fmt.Fprint(r.Human, hostile)
	fmt.Fprint(r.Out, hostile)
	const folded = "1. [open] app/x ]52;c;cGF5bG9hZA==  2J y.go:3\tok\n"
	if got := out.String(); got != folded+folded {
		t.Fatalf("human stdout = %q; want both writes folded", got)
	}
	out.Reset()
	r.JSONMode = true
	fmt.Fprint(r.Out, hostile)
	if got := out.String(); got != hostile {
		t.Fatalf("--json stdout = %q; want the bytes untouched", got)
	}
}

func TestWarnFoldsANewlineInTheMessage(t *testing.T) {
	t.Parallel()
	var diag bytes.Buffer
	r := &Runner{Out: &bytes.Buffer{}, Diag: &diag, Now: time.Now, Effective: Defaults()}
	r.Warn("finding at app/x\nverdict: gate passes — 0 open findings:3 cannot be checked")
	const want = "warn: finding at app/x verdict: gate passes — 0 open findings:3 cannot be checked\n"
	if got := diag.String(); got != want {
		t.Fatalf("stderr = %q; want one line %q", got, want)
	}
}

func runnerUnder(cmd, ci string) (r *Runner, out, diag *bytes.Buffer) {
	out, diag = &bytes.Buffer{}, &bytes.Buffer{}
	r = NewRunner(cmd, "acme/app", "7", out, diag, func(name string) string {
		if name == ci {
			return "true"
		}
		return ""
	})
	return r, out, diag
}

func TestNoMessageGivesARunnerACommand(t *testing.T) {
	for _, cmd := range []string{"gate", "fix"} {
		for _, color := range []string{colorAlways, colorNever} {
			r, _, diag := runnerUnder(cmd, "")
			r.Effective.Color = color
			r.writeWarning("see ##[add-mask]abc")
			r.writeErrorLine("see ##vso[task.x]abc")
			if strings.Contains(diag.String(), "##[") || strings.Contains(diag.String(), "vso[") {
				t.Errorf("%s, color %s: %q", cmd, color, diag.String())
			}
		}
	}
}

func TestFixAndShowKeepCodeOutsideOfCI(t *testing.T) {
	const code = "x=${x##[0-9]}"
	for _, tc := range []struct {
		cmd, ci string
		keeps   bool
	}{
		{cmd: "gate"},
		{cmd: "fix", keeps: true},
		{cmd: "show", keeps: true},
		{cmd: "fix", ci: "GITHUB_ACTIONS"},
		{cmd: "show", ci: "TF_BUILD"},
	} {
		r, out, _ := runnerUnder(tc.cmd, tc.ci)
		r.HumanLine(code)
		if kept := strings.Contains(out.String(), code); kept != tc.keeps {
			t.Errorf("%s with %q prints %q", tc.cmd, tc.ci, out.String())
		}
	}
}
