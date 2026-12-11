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

type launchMark struct{ spaces []*os.File }

func markLaunch(cmd *core.Command) (*core.Command, *launchMark, error) {
	if cmd.MemoryCap <= 0 {
		return cmd, nil, nil
	}
	return cmd, &launchMark{}, nil
}

func (m *launchMark) learn(pid int, identity string) bool {
	if m == nil || !firstOfNamespace(pid) {
		return false
	}
	space, err := os.Open(namespaceOf(pid))
	if err != nil {
		return false
	}
	info, err := space.Stat()
	row, alive := readStat(strconv.Itoa(pid), 1)
	if err != nil || !alive || row.identity != identity || m.has(info) {
		_ = space.Close()
		return false
	}
	m.spaces = append(m.spaces, space)
	return true
}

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

func (m *launchMark) holds(pid int) bool {
	if m == nil || len(m.spaces) == 0 {
		return false
	}
	info, err := os.Stat(namespaceOf(pid))
	return err == nil && m.has(info)
}

func (*launchMark) end(context.Context, processReader) (bool, error) { return false, nil }

func (m *launchMark) close() {
	if m == nil {
		return
	}
	for _, space := range m.spaces {
		_ = space.Close()
	}
}
