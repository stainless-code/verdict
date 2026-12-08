package extensioncore

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/hostsandbox"
)

const (
	goosLinux  = "linux"
	goosDarwin = "darwin"

	// childPath is the PATH an extension gets: system directories only, the
	// system's own interpreters first.
	childPath = "/usr/bin:/bin:/usr/sbin:/sbin:/usr/local/bin"

	shell = "/bin/sh"

	devices = "/dev"
)

// seatbeltMemoryDenials refuse the memory the cap cannot count: it samples
// each process, and a named segment or a memory entry stays allocated with no
// process holding its pages. Seatbelt checks a System V object when it is used,
// not when it is made.
const seatbeltMemoryDenials = `(deny ipc-posix-shm-write*)` +
	`(deny ipc-sysv-shm)(deny ipc-sysv-msg)(deny ipc-sysv-sem)` +
	`(deny syscall-mig (kernel-mig-routine ` +
	`_mach_make_memory_entry mach_make_memory_entry_64 mach_make_memory_entry))`

// tempRoots are the shared host temp roots a macOS launch may not read.
var tempRoots = []string{"/tmp", "/private/tmp", "/var/tmp", "/private/var/tmp"}

// emptyRoots are the Linux directories a launch sees as empty: the unix
// sockets in them reach a process that no network namespace stops.
var emptyRoots = []string{"/tmp", "/var/tmp", "/run", "/var/run"}

// box is one launch's sandbox: the run's own directories and what it hides.
type box struct {
	view, bin, tmp string
	// program is the verified copy under bin, beside the tools' copies.
	program string
	// deny are directories the program may not read: the reviewed checkout,
	// its git directory and verdict's cache directory.
	deny []string
	// reviewed is the root the credential table is checked against.
	reviewed string
	inputs   hostsandbox.Inputs
}

// childEnv is the whole environment an extension gets: nothing is inherited.
func (b *box) childEnv(goos string) []string {
	locale := "C.UTF-8"
	if goos == goosDarwin {
		locale = "en_US.UTF-8"
	}
	return []string{
		"PATH=" + childPath, "HOME=" + b.tmp, "TMPDIR=" + b.tmp, "TMP=" + b.tmp, "TEMP=" + b.tmp,
		"XDG_CACHE_HOME=" + filepath.Join(b.tmp, hostsandbox.CacheDir), "LC_ALL=" + locale,
	}
}

// seatbelt is the macOS argv prefix. Seatbelt applies the last matching rule:
// the offline header denies the network and every write; the temp roots and
// the denied directories are denied; the run's own directories are allowed
// back; the credential table is denied last, with every name that starts with
// one of its entries.
func (b *box) seatbelt(hostTemp string) ([]string, error) {
	written, resolved, err := b.inputs.NamedLocations("", b.reviewed)
	if err != nil {
		return nil, err //nolint:wrapcheck // the shared builder's message is the refusal's reason
	}
	credentials := hostsandbox.CleanUnique(slices.Concat(written, resolved))
	own := hostsandbox.ExpandRealpaths([]string{b.view, b.bin})
	writable := hostsandbox.ExpandRealpaths([]string{b.tmp})
	var p strings.Builder
	p.WriteString(hostsandbox.SeatbeltOfflineHeader + `(deny user-preference-write)` + seatbeltMemoryDenials)
	steps := []func() error{
		func() error {
			return hostsandbox.ReadDenials(&p, hostsandbox.ExpandRealpaths(slices.Concat(tempRoots, []string{hostTemp}, b.deny)))
		},
		func() error { return hostsandbox.ReadRules(&p, own) },
		func() error { return hostsandbox.WriteRules(&p, "allow", writable) },
		func() error { return hostsandbox.AncestorMetadata(&p, slices.Concat(own, writable)) },
		func() error {
			p.WriteString(hostsandbox.SeatbeltDeviceWrites + hostsandbox.SeatbeltTTYDenial)
			return nil
		},
		func() error { return hostsandbox.PrefixDenials(&p, credentials) },
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return nil, err
		}
	}
	return []string{hostsandbox.SandboxExecPath, "-p", p.String()}, nil
}

// bwrapPlan is one planned Linux launch.
type bwrapPlan struct {
	hidden  *hostsandbox.Hidden
	unmoved func() error
	prefix  []string
}

// bwrap plans the Linux shape: a read-only host rebuilt around the credential
// table, no network and no other process, empty temp, runtime and denied
// directories, then the run's own. Nothing it can write is held in memory.
func (b *box) bwrap() (*bwrapPlan, error) {
	if err := onDisk(b.tmp); err != nil {
		return nil, err
	}
	written, credentials, err := b.inputs.NamedLocations("", b.reviewed)
	if err != nil {
		return nil, err //nolint:wrapcheck // the shared builder's message is the refusal's reason
	}
	hidden, err := hostsandbox.NewHidden(credentials, nil)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	empty := realDirs(emptyRoots)
	// Planned from the names as written, so the directory a link is in is
	// rebuilt: a file put in the link's place is then not in the sandbox.
	view, mounts, err := b.hostView(slices.Concat(written, credentials), empty)
	if err != nil {
		return nil, err
	}
	covered, err := b.coveredDirs(empty)
	if err != nil {
		return nil, err
	}
	argv := b.mountArgs(view, mounts, credentials, slices.Concat(empty, covered))
	return &bwrapPlan{
		hidden:  hidden,
		unmoved: func() error { return hostsandbox.Unmoved(written, credentials) },
		// The first extra file is the filter ([Host.confined]).
		prefix: append(argv, hostsandbox.SeccompOption, "3", "--new-session", "--die-with-parent", "--"),
	}, nil
}

// hostView is the read-only host and the mounts that rebuild it around the
// credential table.
func (b *box) hostView(credentials, empty []string) (*hostsandbox.View, []string, error) {
	homes, err := b.inputs.Homes()
	if err != nil {
		return nil, nil, err //nolint:wrapcheck // as above
	}
	view, err := hostsandbox.NewView(credentials, homes, append([]string{devices, "/proc"}, empty...), nil)
	if err != nil {
		return nil, nil, err //nolint:wrapcheck // as above
	}
	if location, ok := view.Holds(b.tmp); ok {
		return nil, nil, errExposed(b.tmp, location)
	}
	mounts, err := view.Mounts()
	if err != nil {
		return nil, nil, err //nolint:wrapcheck // as above
	}
	return view, mounts, nil
}

// mountArgs lays the launch out: the host, the emptied directories, the run's
// own, then the credential table over all of it. Every memory filesystem it
// mounts ends read-only, /dev and the /dev/shm in it included, and /dev/zero is
// /dev/full, which reads the same and cannot be mapped as shared memory. No
// capability is kept, which bubblewrap run as root would: one mounts.
func (b *box) mountArgs(view *hostsandbox.View, mounts, credentials, emptied []string) []string {
	argv := slices.Concat([]string{hostsandbox.BwrapTool, hostsandbox.ROBind, "/", "/"}, mounts,
		[]string{
			"--dev", devices, hostsandbox.DevBind, "/dev/full", "/dev/zero", "--proc", "/proc",
			"--unshare-pid", "--unshare-net", hostsandbox.UnshareIPC, hostsandbox.CapDrop, "ALL",
		})
	for _, dir := range emptied {
		argv = append(argv, hostsandbox.Tmpfs, dir)
	}
	argv = append(argv, hostsandbox.ROBind, b.view, b.view, hostsandbox.ROBind, b.bin, b.bin,
		hostsandbox.Bind, b.tmp, b.tmp)
	var hidden []string
	for _, mount := range hostsandbox.CredentialMounts(credentials) {
		argv = append(argv, mount.Argv()...)
		if mount.Dir {
			hidden = append(hidden, mount.Dest)
		}
	}
	argv = append(argv, view.Remounts([]string{b.tmp})...)
	for _, dir := range slices.Concat(hidden, emptied, []string{devices}) {
		argv = append(argv, "--remount-ro", dir)
	}
	return argv
}

// realDirs keeps the paths that are directories themselves: a link into
// another of them is covered by that one's mount.
func realDirs(paths []string) []string {
	var out []string
	for _, path := range paths {
		if info, err := os.Lstat(path); err == nil && info.IsDir() {
			out = append(out, path)
		}
	}
	return out
}

// coveredDirs resolves the denied directories to mount an empty directory
// over, leaving out those an emptied root already hides.
func (b *box) coveredDirs(empty []string) ([]string, error) {
	var out []string
	for _, path := range b.deny {
		resolved, err := hostsandbox.ResolvePath(path)
		if err != nil {
			return nil, err //nolint:wrapcheck // as above
		}
		if isDir(resolved) && !within(resolved, empty) && !within(resolved, out) {
			out = append(out, resolved)
		}
	}
	return out, nil
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// within reports whether path sits in one of dirs.
func within(path string, dirs []string) bool {
	return slices.ContainsFunc(dirs, func(dir string) bool { return hostsandbox.Within(path, dir) })
}
