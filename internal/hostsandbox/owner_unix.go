//go:build unix

package hostsandbox

import (
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// OwnedByAnotherUser reports a file neither you nor root owns.
func OwnedByAnotherUser(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid != 0 && int(stat.Uid) != os.Getuid()
}

// The write bits of a mode's group and other triads.
const (
	groupWrite fs.FileMode = 0o020
	otherWrite fs.FileMode = 0o002
)

// The fields of an /etc/group entry (name, password, id, members) and of an
// /etc/passwd one (name, password, user id, group id, and more).
const (
	nameField    = 0
	idField      = 2
	membersField = 3
	primaryField = 3
	entryFields  = 4
)

// WritableByOthers reports a directory someone besides you and root can add to,
// or a file they can change: another user's, a world-writable one, a
// group-writable one unless the group is yours alone, or one whose access list
// lets another write. A sticky bit changes none of that: it stops others
// removing your entries, not making their own. info is what path leads to.
func WritableByOthers(path string, info fs.FileInfo) bool {
	if writableBy(info, yourOwnGroup) {
		return true
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return !ok || aclLetsOthersWrite(path, stat.Gid, yourOwnGroup)
}

// writableBy is the part of [WritableByOthers] the mode and owner answer, with
// the question about a group given.
func writableBy(info fs.FileInfo, private func(gid uint32) bool) bool {
	perm := info.Mode().Perm()
	if OwnedByAnotherUser(info) || perm&otherWrite != 0 {
		return true
	}
	if perm&groupWrite == 0 {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return !ok || !private(stat.Gid)
}

// yourOwnGroup asks the local account files whether gid is your private group.
// A directory service's accounts are not in them, as an ordinary macOS account
// is not, so there a group that can write counts as shared.
func yourOwnGroup(gid uint32) bool {
	groups, groupsErr := os.ReadFile("/etc/group")
	accounts, accountsErr := os.ReadFile("/etc/passwd")
	return groupsErr == nil && accountsErr == nil &&
		privateGroup(strconv.Itoa(int(gid)), strconv.Itoa(os.Getuid()), entries(groups), entries(accounts))
}

// privateGroup reports that nobody but the user uid is in the group gid, and
// that they are in it or it is named after them, from the entries of
// /etc/group and /etc/passwd. A group not listed is not private.
func privateGroup(gid, uid string, groups, accounts [][]string) bool {
	you := column(accounts, idField, uid, nameField)
	named := column(groups, idField, gid, nameField)
	listed := strings.Join(column(groups, idField, gid, membersField), ",")
	primary := strings.Join(column(accounts, primaryField, gid, nameField), ",")
	members := strings.FieldsFunc(listed+","+primary, func(r rune) bool { return r == ',' })
	isYou := func(name string) bool { return slices.Contains(you, name) }
	if len(named) == 0 || slices.ContainsFunc(members, func(name string) bool { return !isYou(name) }) {
		return false
	}
	return len(members) > 0 || slices.ContainsFunc(named, isYou)
}

// entries splits an account file into its entries of four fields or more.
func entries(file []byte) [][]string {
	var out [][]string
	for line := range strings.Lines(string(file)) {
		fields := strings.Split(strings.TrimSpace(line), ":")
		if len(fields) >= entryFields && !strings.HasPrefix(fields[0], "#") {
			out = append(out, fields)
		}
	}
	return out
}

// column is field want of every entry whose field key is value.
func column(rows [][]string, key int, value string, want int) []string {
	var out []string
	for _, row := range rows {
		if row[key] == value {
			out = append(out, row[want])
		}
	}
	return out
}
