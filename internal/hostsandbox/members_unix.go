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
	getentPath   = "/usr/bin/getent"
	nsswitchPath = "/etc/nsswitch.conf"
	getentWait   = 10 * time.Second
	getentDrain  = time.Second
	getentCap    = 1 << 22
	canRead      = 4
	canWrite     = 2
)

var sourceStores = map[string][]string{
	localFiles: {"/etc/passwd", "/etc/group"},
	"altfiles": {"/lib/passwd", "/lib/group", "/usr/lib/passwd", "/usr/lib/group"},
	"systemd":  {"/etc/userdb", "/run/userdb", "/run/host/userdb", "/usr/local/lib/userdb", "/usr/lib/userdb", "/run/systemd/userdb"},
}

const (
	passwdDatabase     = "passwd"
	groupDatabase      = "group"
	initgroupsDatabase = "initgroups"
	localFiles         = "files"
)

type resolver struct {
	nsswitch func() ([]byte, error)
	getent   func(args ...string) ([]byte, error)
	readable func(sources []string) bool
	goos     string
}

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
	all, errAll := r.getent(groupDatabase)
	byID, errByID := r.getent(groupDatabase, gid)
	accounts, errAccounts := r.getent(passwdDatabase)
	if errAll != nil || errByID != nil || errAccounts != nil {
		return false
	}
	return privateGroup(gid, uid, append(entries(all), entries(byID)...), entries(accounts))
}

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

func answersInFull(source, path string) bool {
	if _, err := os.Stat(path); source == localFiles && err != nil {
		return false
	}
	return readableStore(path)
}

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

func reachable(path string, mode fs.FileMode) bool {
	if mode.IsRegular() {
		return syscall.Access(path, canRead) == nil
	}
	return mode.Type() == fs.ModeSocket && syscall.Access(path, canWrite) == nil
}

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

func keepsGoing(item string) bool {
	switch strings.ToUpper(item) {
	case "", "SUCCESS=RETURN", "SUCCESS=MERGE", "NOTFOUND=CONTINUE", "UNAVAIL=CONTINUE", "TRYAGAIN=CONTINUE":
		return true
	}
	return false
}

func getent(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), getentWait)
	defer cancel()
	cmd := osexec.CommandContext(ctx, getentPath, args...)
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
