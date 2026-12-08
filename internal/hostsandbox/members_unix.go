//go:build unix

package hostsandbox

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/stainless-code/verdict/internal/jq"
)

const (
	// getentPath is the C library's own way to ask NSS, named in full so no
	// PATH chooses what answers.
	getentPath   = "/usr/bin/getent"
	nsswitchPath = "/etc/nsswitch.conf"
	getentWait   = 10 * time.Second
	getentDrain  = time.Second
	getentCap    = 1 << 22
	// The access(2) modes, the same on every Unix.
	canRead  = 4
	canWrite = 2
)

// sourceStores is where each source the rule accepts keeps its records. NSS
// skips a source it cannot read and getent still succeeds, so a member held
// there would go unseen: each store must be missing or readable in full, and
// the local files, which every host has, must be there.
var sourceStores = map[string][]string{
	localFiles: {"/etc/passwd", "/etc/group"},
	"altfiles": {"/lib/passwd", "/lib/group", "/usr/lib/passwd", "/usr/lib/group"},
	"systemd":  {"/etc/userdb", "/run/userdb", "/run/host/userdb", "/usr/local/lib/userdb", "/usr/lib/userdb", "/run/systemd/userdb"},
}

// The databases of nsswitch.conf that say who is in a group. getent
// enumerates the first two by the same names.
const (
	passwdDatabase     = "passwd"
	groupDatabase      = "group"
	initgroupsDatabase = "initgroups"
	// localFiles is the source that reads /etc, which every host has.
	localFiles = "files"
)

// resolver is how a host is asked who is in a group.
type resolver struct {
	nsswitch func() ([]byte, error)
	getent   func(args ...string) ([]byte, error)
	readable func(sources []string) bool
	goos     string
}

// host is the resolver [WritableByOthers] asks: this one, but for the test
// that shows it is asked.
var host = resolver{
	goos:     runtime.GOOS,
	nsswitch: func() ([]byte, error) { return os.ReadFile(nsswitchPath) },
	getent:   getent,
	readable: func(sources []string) bool { return readsEverything("/", sources) },
}

// private reports that the host can list everyone in the group gid, and that
// this is nobody but the user uid (see [privateGroup]). Only Linux can: macOS
// takes members from its directory service, nested groups and network accounts
// among them, which nothing here lists in full.
func (r resolver) private(gid, uid string) bool {
	if r.goos != "linux" {
		return false
	}
	conf, err := r.nsswitch()
	if err != nil {
		return false
	}
	if sources, ok := listsEveryone(conf); !ok || !r.readable(sources) {
		return false
	}
	// Both are asked: the enumeration has each source's own entry for the
	// group, and the lookup by id the one a [SUCCESS=merge] makes of them.
	all, errAll := r.getent(groupDatabase)
	byID, errByID := r.getent(groupDatabase, gid)
	accounts, errAccounts := r.getent(passwdDatabase)
	if errAll != nil || errByID != nil || errAccounts != nil {
		return false
	}
	return privateGroup(gid, uid, append(entries(all), entries(byID)...), entries(accounts))
}

// listsEveryone reports an nsswitch.conf whose account databases name only
// sources that enumerate everything they hold: local files and systemd's own
// records. A directory service such as sss, ldap, nis or winbind need not list
// its accounts, so a member could go unseen. Supplementary membership comes
// from initgroups, so its sources must be ones the group queries read too; a
// database named twice is not read at all. It returns every source named.
func listsEveryone(conf []byte) ([]string, bool) {
	named, ok := accountSources(conf)
	if !ok {
		return nil, false
	}
	group := named[groupDatabase]
	for _, source := range named[initgroupsDatabase] {
		if !slices.Contains(group, source) {
			return nil, false
		}
	}
	all := slices.Concat(named[passwdDatabase], group, named[initgroupsDatabase])
	return all, len(named[passwdDatabase]) > 0 && len(group) > 0
}

// readsEverything reports that every store of sources under root is missing
// or can be read in full by this process, and that the local files exist when
// files is a source.
func readsEverything(root string, sources []string) bool {
	for _, source := range sources {
		for _, store := range sourceStores[source] {
			if !answersInFull(source, filepath.Join(root, store)) {
				return false
			}
		}
	}
	return true
}

// answersInFull reports a store of source that NSS reads in full: one that
// can be read, or is missing where source is not the local files.
func answersInFull(source, path string) bool {
	if _, err := os.Stat(path); source == localFiles && err != nil {
		return false
	}
	return readableStore(path)
}

// readableStore reports a store that is missing, or a file, socket or flat
// directory of them this process can read.
func readableStore(path string) bool {
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return true
	case err != nil:
		return false
	case info.IsDir():
		return readableRecords(path)
	}
	return reachable(path, info.Mode())
}

// readableRecords reports a directory of records this process can read in
// full. Privileged records hold no membership, so they are left to whoever may
// read them; a record that vanished since the listing holds nothing.
func readableRecords(dir string) bool {
	records, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, record := range records {
		if !readableRecord(filepath.Join(dir, record.Name())) {
			return false
		}
	}
	return true
}

// readableRecord reports one record of a directory store this process can
// read, or one it need not.
func readableRecord(name string) bool {
	if strings.HasSuffix(name, ".user-privileged") || strings.HasSuffix(name, ".group-privileged") {
		return true
	}
	info, err := os.Stat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	return err == nil && !info.IsDir() && reachable(name, info.Mode())
}

// reachable reports a record this process can read, or a service socket it
// can connect to. It asks access(2) rather than opening, so a FIFO cannot
// block it.
func reachable(path string, mode fs.FileMode) bool {
	if mode.IsRegular() {
		return syscall.Access(path, canRead) == nil
	}
	return mode.Type() == fs.ModeSocket && syscall.Access(path, canWrite) == nil
}

// accountSources is the sources each account database of nsswitch.conf names,
// or false when one names a source that does not enumerate or appears twice.
func accountSources(conf []byte) (map[string][]string, bool) {
	named := map[string][]string{}
	for line := range strings.Lines(string(conf)) {
		line, _, _ = strings.Cut(line, "#")
		database, sources, ok := strings.Cut(line, ":")
		database = strings.TrimSpace(database)
		if !ok || !slices.Contains([]string{passwdDatabase, groupDatabase, initgroupsDatabase}, database) {
			continue
		}
		listed, ok := listable(sources)
		if _, twice := named[database]; !ok || twice {
			return nil, false
		}
		named[database] = listed
	}
	return named, true
}

// listable reads one database's sources and the actions in brackets between
// them: the sources it names, and whether every one of them enumerates and no
// action can stop a lookup or an enumeration before the last of them.
func listable(sources string) (named []string, ok bool) {
	action := false
	for field := range strings.FieldsSeq(sources) {
		if action || strings.HasPrefix(field, "[") {
			action = !strings.HasSuffix(field, "]")
			ok = keepsGoing(strings.Trim(field, "[]"))
		} else {
			ok = slices.Contains([]string{localFiles, "altfiles", "systemd"}, field)
			named = append(named, field)
		}
		if !ok {
			return named, false
		}
	}
	return named, !action
}

// keepsGoing reports an nsswitch action item that lets NSS go on to the next
// source, or merge with it, as the defaults do: only these pass. Any other,
// such as NOTFOUND=return or a negated status, can end the walk early, so a
// member held by a later source could go unseen.
func keepsGoing(item string) bool {
	switch strings.ToUpper(item) {
	case "", "SUCCESS=RETURN", "SUCCESS=MERGE", "NOTFOUND=CONTINUE", "UNAVAIL=CONTINUE", "TRYAGAIN=CONTINUE":
		return true
	}
	return false
}

// getent is what the host's getent prints for args.
func getent(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), getentWait)
	defer cancel()
	cmd := osexec.CommandContext(ctx, getentPath, args...)
	// Nothing inherited may narrow what the sources answer, as systemd's
	// bypass variables would.
	cmd.Env = []string{}
	cmd.WaitDelay = getentDrain
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, jq.Sealed(getentPath, err)
	}
	if err := cmd.Start(); err != nil {
		return nil, jq.Sealed(getentPath, err)
	}
	out, readErr := io.ReadAll(io.LimitReader(pipe, getentCap+1))
	if len(out) > getentCap {
		cancel()
	}
	waitErr := cmd.Wait()
	switch {
	case len(out) > getentCap:
		return nil, jq.NewErrf("%s printed over %d bytes", getentPath, getentCap)
	case readErr != nil:
		return nil, jq.Sealed(getentPath, readErr)
	case waitErr != nil:
		return nil, jq.Sealed(getentPath, waitErr)
	}
	return out, nil
}
