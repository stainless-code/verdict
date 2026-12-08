package hostsandbox

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stainless-code/verdict/internal/testenv"
)

type aclEntry struct {
	tag, perm uint16
	id        uint32
}

// accessList is a POSIX access list with the entries between the owner's and
// everybody else's, under mask.
func accessList(mask uint16, owningGroup uint16, named ...aclEntry) []byte {
	const none = 0xFFFFFFFF
	entries := []aclEntry{{tag: 0x01, perm: 7, id: none}}
	for _, e := range named {
		if e.tag == posixUser {
			entries = append(entries, e)
		}
	}
	entries = append(entries, aclEntry{tag: posixGroupObj, perm: owningGroup, id: none})
	for _, e := range named {
		if e.tag == posixGroup {
			entries = append(entries, e)
		}
	}
	entries = append(entries, aclEntry{tag: posixMask, perm: mask, id: none}, aclEntry{tag: 0x20, id: none})
	out := binary.LittleEndian.AppendUint32(nil, posixVersion)
	for _, e := range entries {
		out = binary.LittleEndian.AppendUint16(out, e.tag)
		out = binary.LittleEndian.AppendUint16(out, e.perm)
		out = binary.LittleEndian.AppendUint32(out, e.id)
	}
	return out
}

// TestAccessListsThatLetOthersWrite pins what a mode does not show: an entry
// that lets someone else write what only you could, even where the owning group
// is yours alone.
func TestAccessListsThatLetOthersWrite(t *testing.T) {
	const other, private, shared = 4242, 5001, 5002
	me := uint32(os.Getuid())
	isPrivate := func(gid uint32) bool { return gid == private }
	for name, tc := range map[string]struct {
		list []byte
		want bool
	}{
		"none":                    {},
		"another user":            {list: accessList(7, 0, aclEntry{posixUser, 6, other}), want: true},
		"another user, masked":    {list: accessList(5, 0, aclEntry{posixUser, 7, other})},
		"another user reads":      {list: accessList(7, 0, aclEntry{posixUser, 5, other})},
		"your own":                {list: accessList(7, 0, aclEntry{posixUser, 7, me})},
		"root's":                  {list: accessList(7, 0, aclEntry{posixUser, 7, 0})},
		"a shared group":          {list: accessList(7, 0, aclEntry{posixGroup, 2, shared}), want: true},
		"your private group":      {list: accessList(7, 0, aclEntry{posixGroup, 7, private})},
		"the shared owning group": {list: accessList(7, 7, aclEntry{posixUser, 4, other}), want: true},
	} {
		t.Run(name, func(t *testing.T) {
			if got := aclLetsOthersWrite(listedDir(t, tc.list), shared, isPrivate); got != tc.want {
				t.Errorf("aclLetsOthersWrite = %v, want %v", got, tc.want)
			}
		})
	}
}

// listedDir is a new directory of yours with the access list, none when nil.
func listedDir(t *testing.T, list []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "x")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if list == nil {
		return path
	}
	err := syscall.Setxattr(path, posixACL, list, 0)
	if errors.Is(err, syscall.EOPNOTSUPP) {
		testenv.SkipMechanismf(t, "no access lists here: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// TestAGrantBehindAPrivateGroupCounts asks the whole rule about a directory
// whose group bits show only the list's mask.
func TestAGrantBehindAPrivateGroupCounts(t *testing.T) {
	path := listedDir(t, accessList(7, 0, aclEntry{posixUser, 7, 4242}))
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !WritableByOthers(path, info) {
		t.Error("a directory another user can write by its access list passed")
	}
}

// TestAnAccessListThatCannotBeReadCounts pins that the rule fails closed.
func TestAnAccessListThatCannotBeReadCounts(t *testing.T) {
	nobody := func(uint32) bool { return false }
	if !aclLetsOthersWrite(filepath.Join(t.TempDir(), "gone"), 0, nobody) {
		t.Error("an access list that cannot be read passed")
	}
	whole := accessList(7, 0)
	for name, data := range map[string][]byte{
		"empty": {}, "cut short": whole[:len(whole)-1], "another version": append([]byte{9}, whole[1:]...),
	} {
		if !posixGrants(data, 0, 0, nobody) {
			t.Errorf("a list that is %s passed", name)
		}
	}
}

// nfsList is an NFSv4 access list of allow entries.
func nfsList(entries map[string]uint32) []byte {
	out := binary.BigEndian.AppendUint32(nil, uint32(len(entries)))
	for who, access := range entries {
		for _, word := range []uint32{nfsAllow, 0, access, uint32(len(who))} {
			out = binary.BigEndian.AppendUint32(out, word)
		}
		out = append(out, who...)
		out = append(out, make([]byte, (4-len(who)%4)%4)...)
	}
	return out
}

func TestNFSAccessLists(t *testing.T) {
	const read, write = 0x1, 0x2
	private := func(gid uint32) bool { return gid == 1 }
	for name, tc := range map[string]struct {
		data []byte
		gid  uint32
		want bool
	}{
		"the mode's own":      {data: nfsList(map[string]uint32{"OWNER@": read | write, "GROUP@": read, "EVERYONE@": read})},
		"everyone writes":     {data: nfsList(map[string]uint32{"EVERYONE@": write}), want: true},
		"a named user writes": {data: nfsList(map[string]uint32{"alice@example.invalid": write}), want: true},
		"your private group":  {data: nfsList(map[string]uint32{"GROUP@": write}), gid: 1},
		"a shared group":      {data: nfsList(map[string]uint32{"GROUP@": write}), gid: 2, want: true},
		"cut short":           {data: nfsList(map[string]uint32{"OWNER@": read})[:9], want: true},
		"empty":               {data: nil, want: true},
	} {
		t.Run(name, func(t *testing.T) {
			if got := nfsGrants(tc.data, tc.gid, private); got != tc.want {
				t.Errorf("nfsGrants = %v, want %v", got, tc.want)
			}
		})
	}
}
