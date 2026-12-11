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

var tempRoots = []string{"/tmp", "/private/tmp", "/var/tmp", "/private/var/tmp"}

// emptyRoots are the Linux directories a launch sees as empty: the unix
// sockets in them reach a process that no network namespace stops.
var emptyRoots = []string{"/tmp", "/var/tmp", "/run", "/var/run"}

type box struct {
	view, bin, tmp string
	program        string
	deny           []string
	reviewed       string
	inputs         hostsandbox.Inputs
}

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

type bwrapPlan struct {
	hidden  *hostsandbox.Hidden
	unmoved func() error
	prefix  []string
}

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
		prefix:  append(argv, "--new-session", "--die-with-parent", "--"),
	}, nil
}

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

func realDirs(paths []string) []string {
	var out []string
	for _, path := range paths {
		if info, err := os.Lstat(path); err == nil && info.IsDir() {
			out = append(out, path)
		}
	}
	return out
}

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

func within(path string, dirs []string) bool {
	return slices.ContainsFunc(dirs, func(dir string) bool { return hostsandbox.Within(path, dir) })
}
