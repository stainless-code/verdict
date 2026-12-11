//go:build unix

package exec_test

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
)

func TestStdoutSinkKeepsTheStreamsApart(t *testing.T) { //nolint:revive // one assertion over both commanders
	t.Parallel()
	for name, cmdr := range map[string]core.Commander{"watchdog": coreexec.Watchdog{}, "runner": coreexec.Runner{}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var sink strings.Builder
			res, err := cmdr.Run(t.Context(), &core.Command{
				Argv:       []string{"sh", "-c", "echo warn >&2; echo 0123456789"},
				StdoutSink: &sink,
				OutputCap:  8,
			})
			if err != nil {
				t.Fatal(err)
			}
			if sink.String() != "0123456789\n" || res.Stdout != "" || res.Stderr != "warn\n" || !res.StdoutStreamed ||
				res.StdoutTruncated || res.StderrTruncated {
				t.Errorf("sink = %q, result = %+v; want the streams apart", sink.String(), res)
			}
		})
	}
}
