package run

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2" //nolint:depguard // checkouts that can be made again, no secret
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/contenttree"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/testenv"
)

// scene is a checkout made at random from what decides which bytes a copy
// holds: attributes, line endings, encodings, names, and what happened to the
// files since they were committed.
type scene struct {
	t    *testing.T
	rng  *rand.Rand
	root string
	ran  string // what a filter program of the repository leaves
	env  []string
	said []string
}

func (s *scene) git(stdin string, args ...string) error {
	s.t.Helper()
	cmd := exec.CommandContext(s.t.Context(), "git", append([]string{"-C", s.root, "-c", "core.longpaths=true"}, args...)...)
	cmd.Env = append(slices.Clone(s.env), "GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.com",
		"GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.com")
	cmd.Stdin = strings.NewReader(stdin)
	cmd.WaitDelay = 10 * time.Second
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %v: %w: %s", args, err, out)
	}
	return nil
}

func (s *scene) must(args ...string) {
	s.t.Helper()
	if err := s.git("", args...); err != nil {
		s.t.Fatal(err)
	}
}

func (s *scene) sayf(format string, args ...any) {
	s.said = append(s.said, fmt.Sprintf(format, args...))
}

func (s *scene) one(of ...string) string { return of[s.rng.IntN(len(of))] }

func (s *scene) path(rel string) string { return filepath.Join(s.root, filepath.FromSlash(rel)) }

func (s *scene) write(rel, body string) {
	s.t.Helper()
	if err := s.put(rel, body); err != nil {
		s.sayf("no %q here: %v", rel, err)
	}
}

func (s *scene) put(rel, body string) error {
	if err := os.MkdirAll(filepath.Dir(s.path(rel)), 0o755); err != nil {
		return err
	}
	return os.WriteFile(s.path(rel), []byte(body), 0o600)
}

const lfsPointer = "version https://git-lfs.github.com/spec/v1\noid sha256:4d7a214614ab2935c943f9e0ff69d22eadbb8f32b1258daaa5e2ca24d17e2393\nsize 12345\n"

func utf16(text string) string {
	out := []byte{0xff, 0xfe}
	for _, b := range []byte(text) {
		out = append(out, b, 0)
	}
	return string(out)
}

func (s *scene) body() string {
	return s.one(
		"", "\n", "one\ntwo\n", "one\r\ntwo\r\n", "one\r\ntwo\n", "lone\rcarriage\r", "ends in cr\r", "$Id$\n",
		"$Id: 0123456789012345678901234567890123456789 $\r\n", "bin\x00ary\r\nfile\n", lfsPointer,
		utf16("one\r\ntwo\n"), "\xef\xbb\xbfbom\r\n", strings.Repeat("a", 128<<10-1)+"\r\nacross two reads\n",
		strings.Repeat("0123456789abcdef\r\n", 20_000), fmt.Sprintf("only here %d\n", s.rng.Int()))
}

var odd = []string{
	"plain.txt", "sub/plain.txt", "sub/deeper/x.go", "with space.txt", "sub/tab\there.txt", "new\nline.txt",
	"quote\"d.txt", "back\\slash.txt", "-dash.txt", ":(top)magic.txt", "*.star", "ümlaut.txt", "u\u0308mlaut.txt",
	"\xff\xfe-no-utf8.txt", "日本/語.txt", "Case.txt", "case.txt", "Dir/a.txt", "dir/a.txt", "run.sh", "a.big",
	"x.utf16", "x.id", "x.crlf", "x.bin", "docs/.gitattributes", ".env", "sub/.env", "id_rsa", "sub/server.pem",
	"CLAUDE.md", "sub/AGENTS.md", ".claude/settings.json", "sub/.claude/agents/a.md", ".mcp.json", ".github/agents/a.md",
	".cursor/rules/a.mdc", "bunfig.toml", ".verdict/loop/1/round.json", ".verdict/.gitignore", ".verdict/notes.md",
	strings.Repeat("long-name-"+strings.Repeat("x", 90)+"/", 6) + "end.txt",
}

func (s *scene) attributes() string {
	var b strings.Builder
	for range s.rng.IntN(6) {
		fmt.Fprintf(&b, "%s %s\n", s.one("*", "*.txt", "sub/**", "*.big", "*.id", "*.utf16", "*.crlf", "*.bin", "Case.txt"),
			s.one("text", "text=auto", "-text", "!text", "eol=lf", "eol=crlf", "text eol=crlf", "ident", "-ident", "binary",
				"working-tree-encoding=UTF-16", "working-tree-encoding=no-such", "filter=lfs", "filter=evil", "crlf", "-crlf"))
	}
	return b.String()
}

func newScene(t *testing.T, seed uint64) *scene {
	t.Helper()
	s := &scene{t: t, rng: rand.New(rand.NewPCG(seed, 7)), root: mustResolve(t, t.TempDir())}
	s.configure()
	attrs := s.attributes()
	s.write(".gitattributes", attrs)
	s.sayf("attributes:\n%s", attrs)
	s.write(".gitignore", "ignored/\n")
	for _, name := range odd {
		if s.rng.IntN(3) > 0 {
			s.write(name, s.body())
		}
	}
	s.commit(attrs)
	s.happen()
	return s
}

func (s *scene) configure() {
	s.t.Helper()
	eol := s.one("true", "input", "false")
	s.env = testenv.GitSetting(testenv.Base(nil), "core.autocrlf", eol)
	s.sayf("autocrlf=%s", eol)
	s.must("init", "-q")
	s.ran = filepath.Join(s.t.TempDir(), "ran")
	for _, driver := range []string{"lfs", "evil"} {
		s.must("config", "filter."+driver+".clean", "touch '"+filepath.ToSlash(s.ran)+"'; cat .gitattributes; echo %f; cat")
		s.must("config", "filter."+driver+".required", "true")
	}
}

func (s *scene) commit(attrs string) {
	s.t.Helper()
	if !s.stage("add", "-A", "-f") {
		// Nothing with an encoding that git cannot read is ever committed.
		s.write(".gitattributes", "")
		if !s.stage("add", "-A", "-f") {
			s.t.Fatal(s.said)
		}
		s.write(".gitattributes", attrs)
	}
	s.must("commit", "-q", "--allow-empty", "--no-verify", "-m", "base")
}

func (s *scene) stage(args ...string) bool {
	s.t.Helper()
	off := []string{"-c", "filter.lfs.clean=", "-c", "filter.lfs.required=false", "-c", "filter.evil.clean=", "-c", "filter.evil.required=false"}
	if err := s.git("", append(off, args...)...); err != nil {
		s.sayf("not staged: %v", err)
		return false
	}
	return true
}

func (s *scene) tracked() []string {
	s.t.Helper()
	cmd := exec.CommandContext(s.t.Context(), "git", "-C", s.root, "ls-files", "-z")
	cmd.Env = s.env
	cmd.WaitDelay = 10 * time.Second
	out, err := cmd.Output()
	if err != nil {
		s.t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00") // .gitignore is always there
}

func (s *scene) happen() {
	s.t.Helper()
	names := s.tracked()
	s.sayf("%d paths are tracked", len(names))
	for range s.rng.IntN(8) {
		name := s.one(names...)
		what := s.one("edit", "edit", "delete", "exec", "link", "dangling", "folder", "flag", "forget attributes")
		s.sayf("%s %q", what, name)
		s.change(what, name)
	}
	if s.rng.IntN(3) == 0 {
		s.write("added.txt", s.body())
		s.write("sub/.env.local", "KEY=intent to add\n")
		s.stage("add", "-f", "-N", "added.txt", "sub/.env.local")
	}
	if s.rng.IntN(4) == 0 {
		s.must("update-index", "--add", "--cacheinfo", "160000,1111111111111111111111111111111111111111,modules/one")
		s.sayf("submodule")
	}
	if s.rng.IntN(4) == 0 {
		name := s.one(names...)
		s.sayf("swap the folder of %q", name)
		s.swapFolder(name)
	}
	if s.rng.IntN(5) == 0 {
		s.sayf("sparse")
		if err := s.git("", "sparse-checkout", "set", "--cone", "sub"); err != nil {
			s.sayf("not sparse: %v", err)
		}
	}
	s.twoSpellings()
	s.otherAttributes()
	s.write("ignored/secret.txt", "never copied\n")
	s.write("untracked.txt", "never copied\n")
}

// otherAttributes puts some deeper down, where most scenes have none in the
// index.
func (s *scene) otherAttributes() {
	s.t.Helper()
	if s.rng.IntN(3) > 0 {
		return
	}
	name, attrs := s.one("sub", "docs", "Dir", "Pair", "sub/deeper")+"/.gitattributes", s.attributes()
	s.write(name, attrs)
	s.sayf("attributes in %s:\n%s", name, attrs)
}

func (s *scene) change(what, name string) {
	s.t.Helper()
	at := s.path(name)
	gone := func() error { return os.RemoveAll(at) }
	do := map[string]func() error{
		"edit":              func() error { return errors.Join(gone(), s.put(name, s.body())) },
		"delete":            gone,
		"exec":              func() error { return os.Chmod(at, 0o700) },
		"link":              func() error { return errors.Join(gone(), os.Symlink(s.path(".gitignore"), at)) },
		"dangling":          func() error { return errors.Join(gone(), os.Symlink("nowhere", at)) },
		"folder":            func() error { return errors.Join(gone(), os.MkdirAll(filepath.Join(at, "in it"), 0o755)) },
		"forget attributes": func() error { return os.Remove(s.path(".gitattributes")) },
		"flag": func() error {
			flag := s.one("--skip-worktree", "--assume-unchanged")
			return errors.Join(s.git(name+"\x00", "update-index", flag, "-z", "--stdin"), s.put(name, s.body()))
		},
	}
	if err := do[what](); err != nil {
		s.sayf("not done: %v", err)
	}
}

// twoSpellings has the index name one folder in two ways, as commits from
// different disks can. Here they may be one folder or two.
func (s *scene) twoSpellings() {
	s.t.Helper()
	pairs := [][2]string{
		{"Pair/one.txt", "pair/two.txt"},
		{"pair/Sub/one.txt", "Pair/sub/two.txt"},
		{"sub/Pair/deep/one.txt", "sub/pair/Deep/two.txt"},
		{"caf\u00e9/one.txt", "cafe\u0301/two.txt"},
		{"CAF\u00c9/sub/one.txt", "cafe\u0301/Sub/two.txt"},
		{"Pair/same.txt", "pair/same.txt"},
	}
	for range s.rng.IntN(3) {
		for _, name := range pairs[s.rng.IntN(len(pairs))] {
			s.write(name, s.body())
			if err := s.git("", "update-index", "--add", "--cacheinfo", "100644,"+s.blob(name)+","+name); err != nil {
				s.t.Fatal(err)
			}
			s.sayf("in the index as %+q", name)
		}
	}
}

func (s *scene) blob(name string) string {
	s.t.Helper()
	cmd := exec.CommandContext(s.t.Context(), "git", "-C", s.root, "hash-object", "-w", "--no-filters", "--", s.path(name))
	cmd.Env = s.env
	cmd.WaitDelay = 10 * time.Second
	out, err := cmd.Output()
	if err != nil {
		s.t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func (s *scene) swapFolder(name string) {
	dir := filepath.Dir(s.path(name))
	if dir == s.root {
		return
	}
	if err := os.Rename(dir, s.path("ignored-was")); err != nil {
		s.sayf("not done: %v", err)
		return
	}
	to := s.one(s.path("ignored-was"), s.t.TempDir())
	if err := os.Symlink(to, dir); err != nil {
		s.sayf("not done: %v", err)
	}
}

// taken is all that later steps know of a copy.
type taken struct {
	files                    map[string]string
	links, secrets, config   []string
	secretRules, configRules []string
}

func (s *scene) copyWith(take func(*workspace, string, *withheld) (string, error)) (*taken, error) {
	s.t.Helper()
	w := &workspace{
		git:      contenttree.Git{Cmdr: coreexec.Runner{}, Root: s.root, Env: s.env},
		deadline: time.Now().Add(time.Hour), name: "tree",
	}
	rule, err := newWithheld(s.t.TempDir())
	if err != nil {
		s.t.Fatal(err)
	}
	if err := os.RemoveAll(s.ran); err != nil {
		s.t.Fatal(err)
	}
	dir, err := take(w, s.t.TempDir(), rule)
	if _, lerr := os.Lstat(s.ran); lerr == nil {
		s.t.Error("a filter program of the repository ran")
	}
	if err != nil {
		return nil, err
	}
	out := &taken{files: s.held(dir), links: w.dropped}
	secrets, masked := w.secrets.sorted(), w.masked.sorted()
	out.secrets, out.secretRules, out.config, out.configRules = secrets.paths, secrets.entries, masked.paths, masked.entries
	if err := w.unchanged(dir); err != nil {
		s.t.Error(err)
	}
	return out, contenttree.RemoveTree(dir)
}

// held is every file of dir with its mode and bytes, and every submodule. Other
// empty directories are nothing that git has.
func (s *scene) held(dir string) map[string]string {
	s.t.Helper()
	out := map[string]string{}
	if err := walkRel(dir, func(p, rel string, d fs.DirEntry) error {
		switch {
		case rel == "modules/one":
			out[rel] = "submodule"
			return nil
		case d.IsDir():
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(p)
		out[rel] = fmt.Sprintf("%v %q", info.Mode(), raw)
		return err
	}); err != nil {
		s.t.Fatal(err)
	}
	return out
}

func (s *scene) newTake(w *workspace, base string, rule *withheld) (string, error) {
	left := newSieve(w.git.Root, rule)
	dir, sums, err := w.git.CopyUnder(s.t.Context(), base, w.deadline, left.take)
	if err != nil {
		return "", err
	}
	w.sums = sums
	err = w.seal(dir, left)
	if held := sumsOf(s.t, dir); err == nil && !maps.Equal(w.sums, held) {
		s.t.Errorf("the sums name %d files, and the copy holds %d or others", len(w.sums), len(held))
	}
	return dir, err
}

func (s *scene) oldTake(w *workspace, base string, rule *withheld) (string, error) {
	return w.oldTake(s.t.Context(), base, rule)
}

const scenes = 60

func TestTheCopyIsWhatAGitWorktreeHeld(t *testing.T) {
	t.Parallel()
	var copied atomic.Int64
	t.Cleanup(func() { requireBoth(t, copied.Load()) })
	for seed := range uint64(scenes) {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			t.Parallel()
			s := newScene(t, seed)
			t.Cleanup(s.show)
			if s.compare() {
				copied.Add(1)
			}
		})
	}
}

func requireBoth(t *testing.T, copied int64) {
	t.Helper()
	if copied < scenes/2 || copied == scenes {
		t.Errorf("%d of %d scenes copied: they no longer show copies and refusals", copied, scenes)
	}
}

func (s *scene) show() {
	if s.t.Failed() {
		s.t.Logf("the scene:\n%s", strings.Join(s.said, "\n"))
	}
}

// compare reports whether there was a copy to compare.
func (s *scene) compare() bool {
	s.t.Helper()
	want, wantErr := s.copyWith(s.oldTake)
	got, gotErr := s.copyWith(s.newTake)
	if wantErr != nil && strings.Contains(wantErr.Error(), "holds tree") {
		// The old way looked at its copy once more, without the attributes that
		// nobody tracks, and refused if they had counted.
		return gotErr == nil
	}
	if (wantErr == nil) != (gotErr == nil) {
		s.t.Errorf("the copy says %v, and the worktree %v", gotErr, wantErr)
	}
	if wantErr != nil || gotErr != nil {
		return false
	}
	requireSame(s.t, got, want)
	return true
}

func requireSame(t *testing.T, got, want *taken) {
	t.Helper()
	names := slices.Concat(slices.Collect(maps.Keys(got.files)), slices.Collect(maps.Keys(want.files)))
	slices.Sort(names)
	for _, name := range slices.Compact(names) {
		if got.files[name] != want.files[name] {
			t.Errorf("%q is %.80s, want %.80s", name, cmp.Or(got.files[name], "missing"), cmp.Or(want.files[name], "missing"))
		}
	}
	got.files, want.files = nil, nil
	if g, w := fmt.Sprintf("%+q", *got), fmt.Sprintf("%+q", *want); g != w {
		t.Errorf("left out %s, want %s", g, w)
	}
}
