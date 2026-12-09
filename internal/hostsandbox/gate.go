package hostsandbox

import (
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

// bwrap takes paths and opens them when it gets to each mount, so a rename or
// a link put along one since the argv was written changes what is mounted, or
// where. A [Gate] holds the command after the last mount (--block-fd) and lets
// it start only once the finished sandbox is the one that was planned: every
// mount at the path it was written for, showing what that path names and
// nothing the launch hides.

const (
	// gateMark is made after the last mount: once the process holds it, its
	// root is the finished one. /dev is the sandbox's own, so no host entry
	// stands in for it.
	gateMark = "/dev/.verdict-gate"
	// gateWait bounds the retries while the sandbox may not be inspected.
	gateWait = 10 * time.Second
	// gatePoll is the longest pause between two looks.
	gatePoll = 10 * time.Millisecond
	// gateReportCap bounds bwrap's report of the sandbox's process.
	gateReportCap = 4 << 10
	// mountFields is how many fields a mountinfo line has up to its mount point.
	mountFields = 5
	// firstExtraFD is the descriptor a child sees its first extra file as.
	firstExtraFD = 3
	// tmpfsType is the filesystem --tmpfs mounts.
	tmpfsType = "tmpfs"
	// roBindFDOption binds an open directory.
	roBindFDOption = "--ro-bind-fd"
)

// seccompOption names the descriptor of a [SeccompFilter]. Only the gate
// writes it: a launch that names its own is refused as unreadable.
const seccompOption = "--seccomp"

// everyCapability is [CapDrop]'s operand for all of them.
const everyCapability = "ALL"

// The mounts a launch that bounds its memory adds.
const (
	DevBind     = "--dev-bind"
	CapDrop     = "--cap-drop"
	UnshareIPC  = "--unshare-ipc"
	devicesRoot = "/dev"
)

// bwrapOperands is how many arguments each option a gated argv holds takes.
var bwrapOperands = map[string]int{
	ROBind: 2, Bind: 2, roBindTryOption: 2, roBindFDOption: 2, symlinkOption: 2,
	Tmpfs: 1, dirOption: 1, remountOption: 1, "--dev": 1, "--proc": 1,
	"--unshare-pid": 0, "--unshare-net": 0, "--new-session": 0, "--die-with-parent": 0,
	DevBind: 2, CapDrop: 1, UnshareIPC: 0,
}

// systemRoots are the roots a sandbox replaces, which only root can relink.
var systemRoots = []string{"/tmp", "/var/tmp", "/run", "/var/run", "/dev", "/proc"}

// Gate is one held bwrap launch.
type Gate struct {
	done    chan struct{}
	stopped chan struct{}
	unmoved func() error
	hidden  *Hidden
	refused error
	filter  *os.File // the system call filter bwrap loads
	report  *os.File // bwrap names the sandbox's process here
	release *os.File // a byte here starts the command
	wait    *os.File // the end bwrap reads it from
	// Argv and Files are the launch to spawn: the argv given, held and
	// filtered, and the extra files with the gate's three after them.
	Argv   []string
	Files  []*os.File
	mounts []mount
	// started is set once the command was let start; read it after [Gate.Finish].
	started bool
}

// mount is one mount nothing mounts over later.
type mount struct {
	held    *Held // the source as it was before bwrap ran, nil for none
	option  string
	source  string // the host path bound, "" for none
	led     string // where the source led before bwrap ran
	at      string // the destination as written
	through string // where the destination leads, for a bind that follows links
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
	// No filter, no launch: nothing here runs one without it.
	if g.filter, err = SeccompFilter(runtime.GOARCH, rules); err != nil {
		releaseSources(g.mounts)
		return nil, err
	}
	if err := g.open(); err != nil {
		releaseSources(g.mounts)
		_ = g.filter.Close()
		return nil, jq.Sealed("open the sandbox's gate", err)
	}
	// The mark is a directory in /dev, so it goes ahead of the remount that
	// turns /dev read-only; both are done before the command can start.
	if at := remountOfDevices(argv[:end]); at > 0 {
		end = at
	}
	fd := firstExtraFD + len(extra)
	g.Files = append(slices.Clone(extra), g.filter, g.report, g.wait)
	held := []string{
		seccompOption, strconv.Itoa(fd), "--info-fd", strconv.Itoa(fd + 1), "--block-fd", strconv.Itoa(fd + 2),
	}
	// A verdict run as root would hand the command what it takes to undo the
	// mounts, so no builder may leave that out.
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

// remountOfDevices is where options turn /dev read-only, 0 for nowhere.
func remountOfDevices(options []string) int {
	for i := 1; i+1 < len(options); i++ {
		if options[i] == remountOption && options[i+1] == devicesRoot {
			return i
		}
	}
	return 0
}

// open makes the report file and the release pipe. The report is a file, not a
// pipe, so waiting for it blocks no goroutine on a read.
func (g *Gate) open() error {
	report, err := os.CreateTemp("", "verdict-gate-*")
	if err != nil {
		return err //nolint:wrapcheck // sealed by the caller
	}
	// Unlinked while open; where that fails, Finish removes it.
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

// holdSources holds every bound source until [releaseSources], refusing the
// launch when one cannot be: without it, a file swapped in there could not be
// told from it. A -try source that is already gone has nothing to hold, and
// only what its path names when the gate checks can match.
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

// releaseSources closes what [holdSources] opened.
func releaseSources(mounts []mount) {
	for _, m := range mounts {
		m.held.Close()
	}
}

// watch waits for the finished sandbox, checks it, and starts the command or
// kills it. A bwrap that ends before that has run nothing.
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
		// Before the release end closes, which would start the command.
		g.kill(child)
	}
}

// kill stops the sandbox's process, adding a failure to the refusal.
func (g *Gate) kill(child int) {
	process, err := os.FindProcess(child)
	if err == nil {
		err = process.Kill()
	}
	if err != nil && !errors.Is(err, os.ErrProcessDone) {
		g.refused = jq.NewErrf("%v; and the sandbox's process could not be stopped (%v)", g.refused, err)
	}
}

// await waits for the sandbox's process to hold the mark, returning 0 once the
// launch is over without it.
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

// marked reports whether the wait for child is over: its root holds the mark,
// or past the deadline it still may not be looked at.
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

// child is the sandbox's process, 0 until bwrap has reported it.
func (g *Gate) child() int {
	var report struct {
		Child int `json:"child-pid"`
	}
	if json.NewDecoder(io.NewSectionReader(g.report, 0, gateReportCap)).Decode(&report) != nil {
		return 0
	}
	return report.Child
}

// check compares the finished sandbox of the process under proc with the plan.
func (g *Gate) check(proc string) error {
	table, err := mountTable(proc + "/mountinfo")
	if err != nil {
		return jq.NewErrf("the sandbox's mounts cannot be read (%v); nothing ran", err)
	}
	for i := range g.mounts {
		if err := g.checkMount(&g.mounts[i], proc+"/root", table); err != nil {
			return err
		}
	}
	if g.unmoved != nil {
		return g.unmoved()
	}
	return nil
}

// checkMount refuses a mount that is not the one planned, or that shows what
// the launch hides.
func (g *Gate) checkMount(m *mount, root string, table map[string][]string) error {
	if !m.holds(root, table) {
		return jq.NewErrf("%s changed while the sandbox was being built, and bubblewrap did not mount it as "+
			"planned; nothing ran: run it again once nothing is renaming or relinking that path", m.at)
	}
	got, err := m.shown(root, table)
	if err != nil || got == nil {
		return err
	}
	shows, err := g.hidden.shows(got, m.at, m.through)
	if err == nil && shows != "" {
		return jq.NewErrf("%s shows %s under another name; nothing ran: remove that name, or move it back, and "+
			"run it again", m.at, shows)
	}
	return err
}

// shown is the host file or directory the mount shows in the sandbox under
// root, nil for a mount that shows none.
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

// landed is where the mount is in table: as written, or where it leads.
func (m *mount) landed(table map[string][]string) string {
	if _, ok := table[m.at]; ok {
		return m.at
	}
	return m.through
}

// mountTable is the filesystem types mounted at each mount point.
func mountTable(path string) (map[string][]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err //nolint:wrapcheck // worded by the caller
	}
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	table := map[string][]string{}
	for line := range strings.Lines(string(data)) {
		head, tail, ok := strings.Cut(line, " - ")
		fields := strings.Fields(head)
		if !ok || len(fields) < mountFields {
			continue
		}
		point := unescape.Replace(fields[mountFields-1])
		kind, _, _ := strings.Cut(tail, " ")
		table[point] = append(table[point], kind)
	}
	return table, nil
}

// holds reports whether the sandbox under root, with the mounts in table, has
// this mount as planned.
func (m *mount) holds(root string, table map[string][]string) bool {
	at := m.landed(table)
	kinds, mounted := table[at]
	switch {
	case !mounted:
		// A source gone before bwrap reached it leaves nothing to see.
		return m.option == roBindTryOption
	case m.option == Tmpfs:
		return slices.Contains(kinds, tmpfsType)
	case m.source == "":
		return true
	}
	got, err := os.Lstat(root + at)
	return err == nil && m.bound(got)
}

// bound reports whether got is what the source named before bwrap ran, which is
// held, or names now, the source still leading where it did. Either one may be
// a file the host has since renamed another onto.
func (m *mount) bound(got fs.FileInfo) bool {
	if leads(m.option, m.source) != m.led {
		return false
	}
	if m.held != nil && SameFile(got, m.held.Info) {
		return true
	}
	now, err := os.Lstat(m.led)
	// got is what is mounted, which the mount keeps in use, so a file now has
	// its number only by being it.
	return err == nil && SameFile(got, now)
}

// leads is where bwrap's bind of source reads from. An entry listed for a
// rebuilt directory has no link anywhere in it. A writable bind is never a
// link itself; a read-only one of a policy's own path may be.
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

// mountsOfArgv reads the mounts argv makes that nothing mounts over later, and
// where its options end.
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

// mounted drops the mounts this one covers and adds it.
func mounted(mounts []mount, option string, operands []string) []mount {
	if !covers(option, operands) {
		return mounts
	}
	at := operands[len(operands)-1]
	mounts = slices.DeleteFunc(mounts, func(m mount) bool { return Within(m.at, at) || Within(m.through, at) })
	return append(mounts, newMount(option, at, operands[0]))
}

// covers reports whether the option mounts something over a path below "/".
func covers(option string, operands []string) bool {
	switch option {
	case symlinkOption, dirOption, remountOption, CapDrop:
		return false
	}
	return len(operands) > 0 && operands[len(operands)-1] != string(filepath.Separator)
}

// newMount records what one mount at a path should show; first is its first
// operand, the source of a bind.
func newMount(option, at, first string) mount {
	m := mount{option: option, at: at, through: at}
	if option == ROBind || option == Bind || option == roBindTryOption {
		m.source, m.led = first, leads(option, first)
	}
	m.through = destination(&m)
	return m
}

// destination is where a mount may land besides the path as written: a bind of
// a policy's own path follows a link there, and so do the system roots.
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
