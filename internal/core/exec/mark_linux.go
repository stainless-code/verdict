package exec

import (
	"context"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
)

// launchMark is what a capped launch's processes cannot leave: the PID
// namespaces its tree started, the sandbox's among them. Every process in one
// is the launch's, whatever its parent and group. Each namespace is learned
// from its first process, which the tree must hold, and is kept open, so no
// later namespace can answer to its number.
type launchMark struct{ spaces []*os.File }

func markLaunch(cmd *core.Command) (*core.Command, *launchMark, error) {
	if cmd.MemoryCap <= 0 {
		return cmd, nil, nil
	}
	return cmd, &launchMark{}, nil
}

// learn adds the namespace the process pid started at started is the first
// process of, and reports whether that was news.
func (m *launchMark) learn(pid int, started string) bool {
	if m == nil || !firstOfNamespace(pid) {
		return false
	}
	space, err := os.Open(namespaceOf(pid))
	if err != nil {
		return false
	}
	info, err := space.Stat()
	// Read after the open, the start time says the namespace was this process's.
	row, alive := readStat(strconv.Itoa(pid), 1)
	if err != nil || !alive || row.started != started || m.has(info) {
		_ = space.Close()
		return false
	}
	m.spaces = append(m.spaces, space)
	return true
}

// firstOfNamespace reports whether pid is the first process of a PID namespace
// below the reader's own.
func firstOfNamespace(pid int) bool {
	status, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return false
	}
	for line := range strings.Lines(string(status)) {
		if numbers, found := strings.CutPrefix(line, "NSpid:"); found {
			fields := strings.Fields(numbers)
			return len(fields) > 1 && fields[len(fields)-1] == "1"
		}
	}
	return false
}

func namespaceOf(pid int) string { return "/proc/" + strconv.Itoa(pid) + "/ns/pid" }

func (m *launchMark) has(info fs.FileInfo) bool {
	return slices.ContainsFunc(m.spaces, func(space *os.File) bool {
		held, err := space.Stat()
		return err == nil && os.SameFile(held, info)
	})
}

// holds reports whether pid is in one of the launch's namespaces.
func (m *launchMark) holds(pid int) bool {
	if m == nil || len(m.spaces) == 0 {
		return false
	}
	info, err := os.Stat(namespaceOf(pid))
	return err == nil && m.has(info)
}

// end has nothing to sweep: a namespace takes its processes with it.
func (*launchMark) end(context.Context, processReader) (bool, error) { return false, nil }

func (m *launchMark) close() {
	if m == nil {
		return
	}
	for _, space := range m.spaces {
		_ = space.Close()
	}
}
