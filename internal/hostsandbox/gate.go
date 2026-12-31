package hostsandbox

import (
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

const (
	gateMark       = "/dev/.verdict-gate"
	gateWait       = 10 * time.Second
	gatePoll       = 10 * time.Millisecond
	gateReportCap  = 4 << 10
	mountFields    = 5
	firstExtraFD   = 3
	tmpfsType      = "tmpfs"
	roBindFDOption = "--ro-bind-fd"
)

const seccompOption = "--seccomp"

const everyCapability = "ALL"

// The mounts a launch that bounds its memory adds.
const (
	DevBind     = "--dev-bind"
	CapDrop     = "--cap-drop"
	UnshareIPC  = "--unshare-ipc"
	devicesRoot = "/dev"
)

var bwrapOperands = map[string]int{
	ROBind: 2, Bind: 2, roBindTryOption: 2, roBindFDOption: 2, symlinkOption: 2,
	Tmpfs: 1, dirOption: 1, remountOption: 1, "--dev": 1, "--proc": 1,
	"--unshare-pid": 0, "--unshare-net": 0, "--new-session": 0, "--die-with-parent": 0,
	DevBind: 2, CapDrop: 1, UnshareIPC: 0,
}

var systemRoots = []string{"/tmp", "/var/tmp", "/run", "/var/run", "/dev", "/proc"}

// Gate is one held bwrap launch.
type Gate struct {
	done    chan struct{}
	stopped chan struct{}
	unmoved func() error
	hidden  *Hidden
	refused error
	filter  *os.File
	report  *os.File
	release *os.File
	wait    *os.File
	Argv    []string
	Files   []*os.File
	mounts  []mount
	started bool
}

type mount struct {
	held    *Held
	option  string
	source  string
	led     string
	at      string
	through string
}

// NewGate holds argv, a bwrap launch with its runner first, whose extra files
// are extra, under the system call filter for rules. No mount may show what
// hidden knows; unmoved, when set, is asked last whether what the argv was
// planned from still holds. The caller spawns g.Argv with g.Files and always
// calls Finish.
func NewGate(argv []string, extra []*os.File, hidden *Hidden, unmoved func() error, rules Rules) (*Gate, error) {
	mounts, end, err := mountsOfArgv(argv)
	if err != nil {
		return nil, err
	}
	g := &Gate{mounts: mounts, hidden: hidden, unmoved: unmoved, done: make(chan struct{}), stopped: make(chan struct{})}
	if err := holdSources(g.mounts); err != nil {
		return nil, err
	}
	if g.filter, err = SeccompFilter(runtime.GOARCH, rules); err != nil {
		releaseSources(g.mounts)
		return nil, err
	}
	if err := g.open(); err != nil {
		releaseSources(g.mounts)
		_ = g.filter.Close()
		return nil, jq.Sealed("open the sandbox's gate", err)
	}
	if at := remountOfDevices(argv[:end]); at > 0 {
		end = at
	}
	fd := firstExtraFD + len(extra)
	g.Files = append(slices.Clone(extra), g.filter, g.report, g.wait)
	held := []string{
		seccompOption, strconv.Itoa(fd), "--info-fd", strconv.Itoa(fd + 1), "--block-fd", strconv.Itoa(fd + 2),
	}
	if !dropsEveryCapability(argv[:end]) {
		held = append(held, CapDrop, everyCapability)
	}
	g.Argv = slices.Concat(argv[:1], held, argv[1:end], []string{dirOption, gateMark}, argv[end:])
	go g.watch()
	return g, nil
}

func dropsEveryCapability(options []string) bool {
	for i := 1; i+1 < len(options); i++ {
		if options[i] == CapDrop && options[i+1] == everyCapability {
			return true
		}
	}
	return false
}

func remountOfDevices(options []string) int {
	for i := 1; i+1 < len(options); i++ {
		if options[i] == remountOption && options[i+1] == devicesRoot {
			return i
		}
	}
	return 0
}

func (g *Gate) open() error {
	report, err := os.CreateTemp("", "verdict-gate-*")
	if err != nil {
		return err //nolint:wrapcheck // sealed by the caller
	}
	_ = storepath.Remove(report.Name())
	g.report = report
	g.wait, g.release, err = os.Pipe()
	if err != nil {
		_ = report.Close()
	}
	return err //nolint:wrapcheck // as above
}

// Finish ends the gate once the launch has returned, and reports why the
// command was never let start, nil when the gate did not stop it.
func (g *Gate) Finish() error {
	close(g.done)
	<-g.stopped
	_, _ = g.report.Close(), g.wait.Close()
	_, _ = g.release.Close(), g.filter.Close()
	_ = storepath.Remove(g.report.Name())
	releaseSources(g.mounts)
	return g.refused
}

// Started reports whether the gate let the command start. A launch that never
// was had bubblewrap end first, without a word from the gate: it ran nothing,
// whatever its exit code says. Read it after [Gate.Finish].
func (g *Gate) Started() bool { return g.started }

func holdSources(mounts []mount) error {
	for i := range mounts {
		m := &mounts[i]
		if m.source == "" {
			continue
		}
		h, err := Hold(m.led)
		switch {
		case m.option == roBindTryOption && errors.Is(err, fs.ErrNotExist):
		case err != nil:
			releaseSources(mounts)
			return jq.NewErrf("%s cannot be held open while bubblewrap mounts it (%v), so a file swapped in there "+
				"could not be told from it; nothing ran: let your user search every directory above it, or raise "+
				"the open-file limit, and run it again", m.led, err)
		}
		m.held = h
	}
	return nil
}

func releaseSources(mounts []mount) {
	for _, m := range mounts {
		m.held.Close()
	}
}

func (g *Gate) watch() {
	defer close(g.stopped)
	child, err := g.await()
	if child == 0 {
		return
	}
	if err == nil {
		err = g.check("/proc/" + strconv.Itoa(child))
	}
	if err == nil {
		_, err = g.release.Write([]byte{0})
	}
	g.started = err == nil
	if err != nil {
		g.refused = err
		g.kill(child)
	}
}

func (g *Gate) kill(child int) {
	process, err := os.FindProcess(child)
	if err == nil {
		err = process.Kill()
	}
	if err != nil && !errors.Is(err, os.ErrProcessDone) {
		g.refused = jq.NewErrf("%v; and the sandbox's process could not be stopped (%v)", g.refused, err)
	}
}

func (g *Gate) await() (int, error) {
	deadline := time.Now().Add(gateWait)
	child := 0
	for pause := time.Millisecond; ; pause = min(2*pause, gatePoll) {
		child = max(child, g.child())
		if over, err := marked(child, deadline); over {
			return child, err
		}
		select {
		case <-g.done:
			return 0, nil
		case <-time.After(pause):
		}
	}
}

func marked(child int, deadline time.Time) (bool, error) {
	if child == 0 {
		return false, nil
	}
	_, err := os.Lstat("/proc/" + strconv.Itoa(child) + "/root" + gateMark)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrPermission) && time.Now().After(deadline):
		return true, jq.NewErrf("the sandbox cannot be inspected before the command starts (%v), so what "+
			"bubblewrap mounted cannot be checked; nothing ran: let this user read its own processes under /proc", err)
	}
	return false, nil
}

func (g *Gate) child() int {
	var report struct {
		Child int `json:"child-pid"`
	}
	if json.NewDecoder(io.NewSectionReader(g.report, 0, gateReportCap)).Decode(&report) != nil {
		return 0
	}
	return report.Child
}

func (g *Gate) check(proc string) error {
	table, err := mountTable(proc + "/mountinfo")
	if err != nil {
		return jq.NewErrf("the sandbox's mounts cannot be read (%v); nothing ran", err)
	}
	churned, err := g.checkMounts(proc+"/root", table)
	if err == nil && g.unmoved != nil {
		err = g.unmoved()
	}
	return cmp.Or(err, churned) //nolint:wrapcheck // both are the gate's own
}

// checkMounts tells a refusal that stands from churned, one that a new plan may
// answer, so that the first goes before the second.
func (g *Gate) checkMounts(root string, table map[string][]string) (churned, err error) {
	for i := range g.mounts {
		err := g.checkMount(&g.mounts[i], root, table)
		if _, again := errors.AsType[*ChurnError](err); again {
			churned, err = err, nil
		}
		if err != nil {
			return churned, err
		}
	}
	return churned, nil
}

func (g *Gate) checkMount(m *mount, root string, table map[string][]string) error {
	if !m.holds(root, table) {
		if g.cameOrWent(m, root, table) {
			return &ChurnError{path: m.at}
		}
		return jq.NewErrf("%q changed while the sandbox was being built, and bubblewrap did not mount it as "+
			"planned; nothing ran: run it again once nothing is renaming or relinking that path", m.at)
	}
	got, err := m.shown(root, table)
	if err != nil || got == nil {
		return err
	}
	shows, err := g.hidden.shows(got, m.at, m.through)
	if err == nil && shows != "" {
		return jq.NewErrf("%q shows %s under another name; nothing ran: remove that name, or move it back, and "+
			"run it again", m.at, shows)
	}
	return err
}

func (m *mount) shown(root string, table map[string][]string) (fs.FileInfo, error) {
	if m.source == "" && m.option != roBindFDOption {
		return nil, nil //nolint:nilnil // a tmpfs, /dev or /proc shows no host file
	}
	at := m.landed(table)
	if _, ok := table[at]; !ok {
		return nil, nil //nolint:nilnil // a source gone before bwrap reached it
	}
	got, err := os.Lstat(root + at)
	if err != nil {
		return nil, jq.NewErrf("what %s shows in the sandbox cannot be read (%v); nothing ran", m.at, err)
	}
	return got, nil
}

func (m *mount) landed(table map[string][]string) string {
	if _, ok := table[m.at]; ok {
		return m.at
	}
	return m.through
}

func mountTable(path string) (map[string][]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err //nolint:wrapcheck // worded by the caller
	}
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	table := map[string][]string{}
	for line := range strings.Lines(string(data)) {
		head, tail, ok := strings.Cut(line, " - ")
		// The kernel escapes the space, but no other character that
		// [strings.Fields] would split a name at.
		fields := strings.Split(head, " ")
		if !ok || len(fields) < mountFields {
			continue
		}
		point := unescape.Replace(fields[mountFields-1])
		kind, _, _ := strings.Cut(tail, " ")
		table[point] = append(table[point], kind)
	}
	return table, nil
}

func (m *mount) holds(root string, table map[string][]string) bool {
	at := m.landed(table)
	kinds, mounted := table[at]
	switch {
	case !mounted:
		return m.option == roBindTryOption
	case m.option == Tmpfs:
		return slices.Contains(kinds, tmpfsType)
	case m.source == "":
		return true
	}
	got, err := os.Lstat(root + at)
	return err == nil && m.bound(got)
}

func (m *mount) bound(got fs.FileInfo) bool {
	if leads(m.option, m.source) != m.led {
		return false
	}
	if m.held != nil && SameFile(got, m.held.Info) {
		return true
	}
	now, err := os.Lstat(m.led)
	return err == nil && SameFile(got, now)
}

func leads(option, source string) string {
	if option == roBindTryOption {
		return source
	}
	whole := source
	if option == Bind {
		whole = filepath.Dir(source)
	}
	resolved, err := filepath.EvalSymlinks(whole)
	switch {
	case err != nil:
		return source
	case option == Bind:
		return filepath.Join(resolved, filepath.Base(source))
	}
	return resolved
}

func mountsOfArgv(argv []string) ([]mount, int, error) {
	var mounts []mount
	i := 1
	for i < len(argv) && argv[i] != "--" && strings.HasPrefix(argv[i], "-") {
		option := argv[i]
		operands, known := bwrapOperands[option]
		if !known || i+operands >= len(argv) {
			return nil, 0, jq.NewErrf("the sandbox's gate cannot read the bwrap argument %q", option)
		}
		mounts = mounted(mounts, option, argv[i+1:i+1+operands])
		i += 1 + operands
	}
	return mounts, i, nil
}

func mounted(mounts []mount, option string, operands []string) []mount {
	if !covers(option, operands) {
		return mounts
	}
	at := operands[len(operands)-1]
	mounts = slices.DeleteFunc(mounts, func(m mount) bool { return Within(m.at, at) || Within(m.through, at) })
	return append(mounts, newMount(option, at, operands[0]))
}

func covers(option string, operands []string) bool {
	switch option {
	case symlinkOption, dirOption, remountOption, CapDrop:
		return false
	}
	return len(operands) > 0 && operands[len(operands)-1] != string(filepath.Separator)
}

func newMount(option, at, first string) mount {
	m := mount{option: option, at: at, through: at}
	if option == ROBind || option == Bind || option == roBindTryOption {
		m.source, m.led = first, leads(option, first)
	}
	m.through = destination(&m)
	return m
}

func destination(m *mount) string {
	follows := m.source != "" && m.source != os.DevNull && m.option != roBindTryOption ||
		m.option == roBindFDOption || slices.Contains(systemRoots, m.at)
	if !follows {
		return m.at
	}
	if resolved, err := ResolvePath(m.at); err == nil {
		return resolved
	}
	return m.at
}

// Unmoved refuses a location that no longer leads to one of resolved, the
// targets the sandbox was planned to hide.
func Unmoved(locations, resolved []string) error {
	for _, location := range locations {
		now, err := ResolvePath(location)
		if err != nil {
			return err
		}
		if !slices.Contains(resolved, now) {
			return jq.NewErrf("the credential path %s was relinked while the sandbox was being built, so it leads "+
				"somewhere the sandbox does not hide; nothing ran: run it again", location)
		}
	}
	return nil
}
