//go:build unix

package hostsandbox

import (
	"cmp"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/stainless-code/verdict/internal/jq"
)

// A stock Linux nsswitch.conf, and the entries of a host where user 501 has a
// private group.
const (
	localSources = "# sources\npasswd:  files systemd\ngroup:   files [SUCCESS=merge] systemd\nhosts:   files dns\n"
	yourGroup    = "you:x:1000:\n"
	yourAccount  = "you:x:501:1000::/home/you:/bin/sh\n"
)

// answers is a host with this nsswitch.conf whose getent prints listing for
// each command line, and fails for one it does not hold.
func answers(goos, nsswitch string, listing map[string]string) resolver {
	return resolver{
		goos:     goos,
		nsswitch: func() ([]byte, error) { return []byte(nsswitch), nil },
		readable: func([]string) bool { return true },
		getent: func(args ...string) ([]byte, error) {
			out, ok := listing[strings.Join(args, " ")]
			if !ok {
				return nil, jq.NewErr("getent failed")
			}
			return []byte(out), nil
		},
	}
}

func onlyYou() map[string]string {
	return map[string]string{"group": yourGroup, "group 1000": yourGroup, "passwd": yourAccount}
}

// groupCase is one host asked about the group 1000; what it leaves out is a
// stock Linux host where only you are in it.
type groupCase struct {
	listing        map[string]string
	goos, nsswitch string
	unread         bool
	want           bool
}

func (c groupCase) host() resolver {
	listing := c.listing
	if listing == nil {
		listing = onlyYou()
	}
	r := answers(cmp.Or(c.goos, "linux"), cmp.Or(c.nsswitch, localSources), listing)
	if c.unread {
		r.readable = func([]string) bool { return false }
	}
	return r
}

// with is [onlyYou] where command prints out instead.
func with(command, out string) map[string]string {
	listing := onlyYou()
	listing[command] = out
	return listing
}

// without is [onlyYou] where command fails.
func without(command string) map[string]string {
	listing := onlyYou()
	delete(listing, command)
	return listing
}

// TestAGroupTheHostCannotListInFullIsShared holds a group to private only when
// the resolver can list everyone in it and finds nobody but you.
func TestAGroupTheHostCannotListInFullIsShared(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]groupCase{
		"your private group":      {want: true},
		"files alone":             {nsswitch: "passwd: files\ngroup: files\ninitgroups: files\n", want: true},
		"initgroups within group": {nsswitch: "passwd: files\ngroup: files altfiles\ninitgroups: files\n", want: true},
		"an image-based system":   {nsswitch: "passwd: files altfiles systemd\ngroup: files altfiles systemd\n", want: true},
		"a spaced action":         {nsswitch: "passwd: files [UNAVAIL=continue TRYAGAIN=continue] systemd\ngroup: files\n", want: true},
		"a merge":                 {nsswitch: "passwd: files\ngroup: files [SUCCESS=merge] systemd\n", want: true},
		"a group that stops":      {nsswitch: "passwd: files\ngroup: altfiles [NOTFOUND=return] files\ninitgroups: files\n"},
		"accounts that stop":      {nsswitch: "passwd: files [NOTFOUND=return] systemd\ngroup: files\n"},
		"a negated status":        {nsswitch: "passwd: files\ngroup: files [!SUCCESS=return] systemd\n"},
		"a merged member":         {listing: with("group 1000", "you:x:1000:them\n")},
		"a member of its own":     {listing: with("group", yourGroup+"you:x:1000:them\n")},
		"another's primary":       {listing: with("passwd", yourAccount+"them:x:502:1000::/:\n")},
		"sss":                     {nsswitch: "passwd: files sss\ngroup: files sss\n"},
		"sss ahead of files":      {nsswitch: "passwd: sss files systemd\ngroup: sss files systemd\n"},
		"ldap for groups only":    {nsswitch: "passwd: files\ngroup: files ldap\n"},
		"ldap for initgroups":     {nsswitch: localSources + "initgroups: files ldap\n"},
		"initgroups past group":   {nsswitch: "passwd: files\ngroup: altfiles\ninitgroups: files\n"},
		"group named twice":       {nsswitch: "passwd: files\ngroup: files\ngroup: files\n"},
		"compat":                  {nsswitch: "passwd: compat\ngroup: compat\n"},
		"no group line":           {nsswitch: "passwd: files\n"},
		"a line with no source":   {nsswitch: "passwd: files\ngroup:\n"},
		"an unclosed action":      {nsswitch: "passwd: files\ngroup: files [SUCCESS=merge sss\n"},
		"no enumeration":          {listing: without("group")},
		"no lookup by id":         {listing: without("group 1000")},
		"no accounts":             {listing: without("passwd")},
		"a store it cannot read":  {unread: true},
		"macOS":                   {goos: "darwin"},
		"a system without a way":  {goos: "freebsd"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := tc.host().private("1000", "501"); got != tc.want {
				t.Errorf("private = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestSourcesThatCannotBeReadAreNotTrusted pins that the rule fails closed.
func TestSourcesThatCannotBeReadAreNotTrusted(t *testing.T) {
	t.Parallel()
	unread := groupCase{}.host()
	unread.nsswitch = func() ([]byte, error) { return nil, fs.ErrNotExist }
	if unread.private("1000", "501") {
		t.Error("a group passed on a host whose sources cannot be read")
	}
}

// TestWritableByOthersAsksTheHostsResolver pins that the resolver, not the
// account files, says who is in a group that can write. It swaps the package's
// resolver, so it does not run in parallel.
func TestWritableByOthersAsksTheHostsResolver(t *testing.T) {
	name := t.TempDir()
	info := chmodded(t, name, 0o775)
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("no owner for %s", name)
	}
	gid, uid := strconv.Itoa(int(stat.Gid)), strconv.Itoa(os.Getuid())
	previous := host
	t.Cleanup(func() { host = previous })
	for members, want := range map[string]bool{"": false, "them": true} {
		group := "you:x:" + gid + ":" + members + "\n"
		host = answers("linux", localSources, map[string]string{
			"group": group, "group " + gid: group, "passwd": "you:x:" + uid + ":" + gid + "::/:\n",
		})
		if got := WritableByOthers(name, info); got != want {
			t.Errorf("WritableByOthers with %q listed = %v, want %v", members, got, want)
		}
	}
}

// TestGetentAnswersOnLinux runs the real getent, which every other case fakes.
func TestGetentAnswersOnLinux(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("getent answers for NSS on Linux")
	}
	out, err := getent("passwd", "0")
	if err != nil || !strings.HasPrefix(string(out), "root:") {
		t.Errorf("getent passwd 0 = %q (%v), want root's entry", out, err)
	}
}

// TestYourPrivateGroupPassesOnLinux asks the host itself about a directory your
// own group can write, where the host has such a group and lists its accounts.
func TestYourPrivateGroupPassesOnLinux(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("user-private groups are a Linux arrangement")
	}
	gid := ownGroup(t)
	name := t.TempDir()
	if err := os.Chown(name, -1, gid); err != nil {
		t.Fatal(err)
	}
	if WritableByOthers(name, chmodded(t, name, 0o775)) {
		t.Error("a directory only your private group can write counts as shared")
	}
}

// ownGroup is the id of your user-private group on a host that lists every
// account, and skips the test on one without.
func ownGroup(t *testing.T) int {
	t.Helper()
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	own, err := user.LookupGroupId(me.Gid)
	if err != nil || own.Name != me.Username {
		t.Skipf("no user-private group here (%v)", err)
	}
	conf, err := os.ReadFile(nsswitchPath)
	if _, ok := listsEveryone(conf); err != nil || !ok {
		t.Skipf("this host cannot list every account (%v)", err)
	}
	gid, err := strconv.Atoi(me.Gid)
	if err != nil {
		t.Fatal(err)
	}
	return gid
}

// TestAStoreThatCannotBeReadIsNotTrusted pins that a source's records count
// only when this process can read every one of them: NSS skips the rest and
// getent still succeeds.
func TestAStoreThatCannotBeReadIsNotTrusted(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	root := t.TempDir()
	for _, name := range []string{"/etc/passwd", "/etc/group", "/usr/lib/userdb/you.group"} {
		store(t, root+name, 0o644)
	}
	store(t, root+"/usr/lib/userdb/them.group-privileged", 0)
	expectReads(t, root, map[string]bool{"files": true, "files altfiles systemd": true})
	store(t, root+"/usr/lib/group", 0)
	store(t, root+"/usr/lib/userdb/them.membership", 0)
	expectReads(t, root, map[string]bool{"files": true, "files altfiles": false, "files systemd": false})
}

// TestMissingLocalFilesAreNotTrusted pins that a host naming files without
// /etc/passwd and /etc/group is shared, even where getent lists only you. It
// needs no permissions, so it runs as root too.
func TestMissingLocalFilesAreNotTrusted(t *testing.T) {
	t.Parallel()
	empty := t.TempDir()
	expectReads(t, empty, map[string]bool{"files": false, "altfiles systemd": true})
	missing := groupCase{nsswitch: "passwd: files\ngroup: altfiles files\ninitgroups: files\n"}.host()
	missing.readable = func(sources []string) bool { return readsEverything(empty, sources) }
	if missing.private("1000", "501") {
		t.Error("a group passed on a host with no /etc/group whose getent lists only you")
	}
}

// store writes a record at path with mode.
func store(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(yourGroup), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// expectReads checks [readsEverything] under root for each list of sources.
func expectReads(t *testing.T, root string, want map[string]bool) {
	t.Helper()
	for sources, ok := range want {
		if got := readsEverything(root, strings.Fields(sources)); got != ok {
			t.Errorf("readsEverything(%s) = %v, want %v", sources, got, ok)
		}
	}
}
