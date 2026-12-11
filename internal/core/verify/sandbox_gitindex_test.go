package verifycore

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func gitIndexSeeds(tb testing.TB) map[string][]byte {
	tb.Helper()
	paths, err := filepath.Glob(filepath.Join("testdata", "gitindex", "*.idx"))
	if err != nil || len(paths) == 0 {
		tb.Fatalf("no git index seeds (%v)", err)
	}
	seeds := map[string][]byte{}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			tb.Fatal(err)
		}
		seeds[filepath.Base(path)] = data
	}
	return seeds
}

func TestGitlinksFromIndexReadsEverySeed(t *testing.T) {
	for name, data := range gitIndexSeeds(t) {
		t.Run(name, func(t *testing.T) {
			if links, reason := gitlinksFromIndex(data); reason != "" || !slices.Equal(links, []string{"lib/sub"}) {
				t.Errorf("gitlinks = %q (reason %q), want [lib/sub]", links, reason)
			}
		})
	}
}

func crashExtendedPastEnd() []byte {
	entry := make([]byte, gitIndexStatLen+gitIndexSHA1Len+gitIndexFlagsLen)
	binary.BigEndian.PutUint32(entry[gitIndexModeOffset:], 0o100644)
	binary.BigEndian.PutUint16(entry[len(entry)-gitIndexFlagsLen:], gitIndexExtended|1)
	return gitIndexBytes(3, entry, nil)
}

func crashVarintOverflow() []byte {
	entry := make([]byte, gitIndexStatLen+gitIndexSHA1Len+gitIndexFlagsLen)
	binary.BigEndian.PutUint32(entry[gitIndexModeOffset:], 0o100644)
	name := append(bytes.Repeat([]byte{gitIndexVarintMore}, 9), 0, 0)
	return gitIndexBytes(gitIndexMaxVersion, entry, name)
}

func gitIndexBytes(version uint32, entry, name []byte) []byte {
	data := append([]byte{}, gitIndexSignature...)
	data = binary.BigEndian.AppendUint32(data, version)
	data = binary.BigEndian.AppendUint32(data, 1)
	data = append(append(data, entry...), name...)
	return append(data, make([]byte, gitIndexSHA1Len)...)
}

func TestGitlinksFromIndexRefusesTheCrashers(t *testing.T) {
	for name, data := range map[string][]byte{
		"extended flags past the end": crashExtendedPastEnd(),
		"varint overflow":             crashVarintOverflow(),
	} {
		t.Run(name, func(t *testing.T) {
			if links, reason := gitlinksFromIndex(data); reason == "" {
				t.Errorf("gitlinks = %q with no refusal, want the index refused", links)
			}
		})
	}
}

func FuzzGitIndex(f *testing.F) {
	for _, data := range gitIndexSeeds(f) {
		f.Add(data)
	}
	f.Add(crashExtendedPastEnd())
	f.Add(crashVarintOverflow())
	f.Fuzz(func(t *testing.T, data []byte) {
		if links, reason := gitlinksFromIndex(data); reason == "" {
			requireWellFormedGitlinks(t, links)
		}
	})
}

func requireWellFormedGitlinks(t *testing.T, links []string) {
	t.Helper()
	for _, link := range links {
		if link == "" || strings.ContainsRune(link, 0) {
			t.Fatalf("accepted gitlink %q", link)
		}
	}
}

func TestSandboxGitlinksRefusesAnOversizedIndex(t *testing.T) {
	index := filepath.Join(t.TempDir(), "index")
	f, err := os.Create(index)
	mustSandboxFS(t, err)
	mustSandboxFS(t, f.Truncate(gitIndexMaxBytes+1))
	mustSandboxFS(t, f.Close())
	links, present, reason := sandboxGitlinks(index)
	if !present || reason != "larger than 64 MiB" {
		t.Errorf("gitlinks = %q (present %v, reason %q), want the size refusal", links, present, reason)
	}
}

func TestGitIndexVarintBoundsItsEncoding(t *testing.T) {
	for _, tc := range []struct {
		data []byte
		want uint64
		ok   bool
	}{
		{data: []byte{0x05}, want: 5, ok: true},
		{data: []byte{0x80, 0x00}, want: 128, ok: true},
		{data: []byte{0x80, 0x80, 0x80, 0x80, 0x00}, want: 0x10204080, ok: true},
		{data: []byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x00}},
	} {
		r := &gitIndexReader{data: tc.data, end: len(tc.data)}
		if got, ok := r.varint(); got != tc.want || ok != tc.ok {
			t.Errorf("varint(% x) = %d, %v; want %d, %v", tc.data, got, ok, tc.want, tc.ok)
		}
	}
}

func TestGitlinksFromIndexRefusesAnEmptyName(t *testing.T) {
	entry := make([]byte, gitIndexStatLen+gitIndexSHA1Len+gitIndexFlagsLen)
	binary.BigEndian.PutUint32(entry[gitIndexModeOffset:], 0o100644)
	data := gitIndexBytes(gitIndexMinVersion, entry, []byte{0, 0})
	if links, reason := gitlinksFromIndex(data); reason == "" {
		t.Errorf("gitlinks = %q with no refusal, want the empty name refused", links)
	}
}
