package hostsandbox

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestSeatbeltLiteralQuotesWhatItCanAndRefusesTheRest(t *testing.T) {
	for in, want := range map[string]string{
		`/a b/(c)`:    `"/a b/(c)"`,
		`/q"uote`:     `"/q\"uote"`,
		`/back\slash`: `"/back\\slash"`,
	} {
		if got, err := SeatbeltLiteral(in); err != nil || got != want {
			t.Errorf("SeatbeltLiteral(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"/new\nline", "/tab\tx", "/del\x7f", "/bad\xffutf8"} {
		if got, err := SeatbeltLiteral(bad); err == nil {
			t.Errorf("SeatbeltLiteral(%q) = %q, want a refusal", bad, got)
		}
	}
}

func TestSeatbeltRegexQuoteMatchesOnlyItself(t *testing.T) {
	if got, want := SeatbeltRegexQuote(`/a.b/c+d/(e)[f]{g}*?^$|\`), `/a\.b/c\+d/\(e\)\[f\]\{g\}\*\?\^\$\|\\`; got != want {
		t.Errorf("SeatbeltRegexQuote = %q, want %q", got, want)
	}
}

func TestExpandRealpathsAddsEverySpelling(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	target := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	got := ExpandRealpaths([]string{filepath.Join(link, "missing", "file")})
	if !slices.Contains(got, filepath.Join(resolved, "missing", "file")) {
		t.Errorf("ExpandRealpaths = %v, want the resolved spelling of the missing tail", got)
	}
	if got := ExpandRealpaths([]string{link}); !slices.Contains(got, resolved) || !slices.Contains(got, link) {
		t.Errorf("ExpandRealpaths(link) = %v, want both the link and its target", got)
	}
}

func TestFilesystemRootSeesThroughALink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	if _, ok := FilesystemRoot(string(filepath.Separator)); !ok {
		t.Error("the filesystem root was not recognized")
	}
	link := filepath.Join(t.TempDir(), "root")
	if err := os.Symlink(string(filepath.Separator), link); err != nil {
		t.Fatal(err)
	}
	if _, ok := FilesystemRoot(link); !ok {
		t.Error("a link to the filesystem root was not recognized")
	}
	if _, ok := FilesystemRoot(t.TempDir()); ok {
		t.Error("a temp directory was taken for the filesystem root")
	}
}

func TestCredentialTableHidesTheAgentLogins(t *testing.T) {
	base := resolvedTempDir(t)
	h, x := filepath.Join(base, "h"), filepath.Join(base, "x")
	got, err := Inputs{
		ChildEnv: []string{
			"HOME=" + h, "CODEX_HOME=" + filepath.Join(x, "codex"), "XDG_DATA_HOME=" + filepath.Join(x, "data"),
			"PI_CODING_AGENT_DIR=" + filepath.Join(x, "pi"), "CLAUDE_CONFIG_DIR=" + filepath.Join(x, "claude"),
			"XDG_CONFIG_HOME=" + filepath.Join(x, "cfg"), "XAUTHORITY=" + filepath.Join(x, "xauth"),
			"OPENCODE_DB=" + filepath.Join(x, "db", "oc.db"),
			"FACTORY_HOME_OVERRIDE=" + filepath.Join(x, "factory"),
		},
	}.CredentialLocations(filepath.Join(base, "r"), false)
	if err != nil {
		t.Fatal(err)
	}
	roots := map[string]string{"h": h, "x": x}
	for _, want := range []string{
		"h/.codex/auth.json", "h/.local/share/opencode/auth.json", "h/.pi/agent/auth.json",
		"h/.claude/.credentials.json", "h/.config/github-copilot", "h/.gemini/oauth_creds.json",
		"h/.config/git/credentials", "x/codex/auth.json", "x/data/opencode/auth.json", "x/pi/auth.json",
		"x/claude/.credentials.json", "x/cfg/github-copilot", "x/cfg/git/credentials",
		"h/.local/share/opencode/mcp-auth.json", "x/data/opencode/mcp-auth.json",
		"h/.Xauthority", "x/xauth", "h/.1password", "h/.bitwarden-ssh-agent.sock",
		"h/Library/Group Containers/2BUA8C4S2C.com.1password",
		"h/Library/Containers/com.maxgoedjen.Secretive.SecretAgent",
		"h/.local/share/opencode", "x/data/opencode", "x/db",
		"h/.factory/auth.v2.file", "h/.factory/auth.v2.key", "h/.factory/auth.v2.keyring",
		"h/.factory/auth.v2.loginkeychain", "h/.factory/auth.encrypted", "h/.factory/auth.json",
		"h/.factory/config.json", "h/.factory/computer-identity", "h/.factory/prem-auth",
		"h/.factory/mcp-oauth.v2.file", "h/.factory/mcp-oauth.v2.key",
		"x/factory/.factory/auth.v2.file", "x/factory/.factory/computer-identity", "x/factory/.factory/prem-auth",
	} {
		root, rest, _ := strings.Cut(want, "/")
		if path := filepath.Join(roots[root], filepath.FromSlash(rest)); !slices.Contains(got, path) {
			t.Errorf("credential locations lack %s:\n%s", path, strings.Join(got, "\n"))
		}
	}
}

func TestCredentialTableHidesARelativeOpenCodeDB(t *testing.T) {
	base := resolvedTempDir(t)
	h, x := filepath.Join(base, "h"), filepath.Join(base, "x")
	mustMkdirAll(t, filepath.Join(x, "opencode"))
	mustMkdirAll(t, filepath.Join(h, ".local", "share", "opencode"))
	got, err := Inputs{ChildEnv: []string{"HOME=" + h, "XDG_DATA_HOME=" + x, "OPENCODE_DB=../moved/oc.db"}}.
		CredentialLocations(filepath.Join(base, "r"), false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{filepath.Join(x, "moved"), filepath.Join(h, ".local", "share", "moved")} {
		if !slices.Contains(got, want) {
			t.Errorf("credential locations lack %s:\n%s", want, strings.Join(got, "\n"))
		}
	}
	memory, err := Inputs{ChildEnv: []string{"HOME=" + h, "OPENCODE_DB=:memory:"}}.
		CredentialLocations(filepath.Join(base, "r"), false)
	if err != nil || slices.Contains(memory, filepath.Join(h, ".local", "share", "opencode", ":memory:")) {
		t.Errorf(":memory: = %v, %v; want no path", memory, err)
	}
}

func TestCredentialTableRefusesToHideAHome(t *testing.T) {
	base := t.TempDir()
	h := filepath.Join(base, "h")
	_, err := Inputs{ChildEnv: []string{"HOME=" + h, "OPENCODE_DB=" + filepath.Join(h, "oc.db")}}.
		CredentialLocations(filepath.Join(base, "r"), false)
	if err == nil || !strings.Contains(err.Error(), "a home, or above one") {
		t.Fatalf("OPENCODE_DB in HOME = %v, want a refusal", err)
	}
}

func TestCredentialTableHidesALinkedOpenCodeDBTarget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	base := resolvedTempDir(t)
	target := filepath.Join(base, "target")
	link := linkedDB(t, base, target)
	got, err := Inputs{ChildEnv: []string{"HOME=" + filepath.Join(base, "h"), "OPENCODE_DB=" + link}}.
		CredentialLocations(filepath.Join(base, "r"), false)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{filepath.Dir(link), resolved} {
		if !slices.Contains(got, want) {
			t.Errorf("credential locations lack %s:\n%s", want, strings.Join(got, "\n"))
		}
	}
}

func linkedDB(t *testing.T, base, target string) string {
	t.Helper()
	link := filepath.Join(base, "link", "oc.db")
	for _, dir := range []string{target, filepath.Dir(link)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(target, "oc.db"), []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(target, "oc.db"), link); err != nil {
		t.Fatal(err)
	}
	return link
}

func TestCredentialTableHidesALinkedDefaultOpenCodeDB(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	base := t.TempDir()
	h, target := filepath.Join(base, "h"), filepath.Join(base, "target")
	data := filepath.Join(h, ".local", "share", "opencode")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	link := linkedDB(t, base, target)
	if err := os.Rename(link, filepath.Join(data, "opencode.db")); err != nil {
		t.Fatal(err)
	}
	got, err := Inputs{ChildEnv: []string{"HOME=" + h}}.CredentialLocations(filepath.Join(base, "r"), false)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got, resolved) {
		t.Errorf("credential locations lack the default database's target %s:\n%s", resolved, strings.Join(got, "\n"))
	}
}

func TestCredentialTableRefusesADataDirLinkedToAHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	base := t.TempDir()
	h := filepath.Join(base, "h")
	share := filepath.Join(h, ".local", "share")
	if err := os.MkdirAll(share, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(h, filepath.Join(share, "opencode")); err != nil {
		t.Fatal(err)
	}
	_, err := Inputs{ChildEnv: []string{"HOME=" + h}}.CredentialLocations(filepath.Join(base, "r"), false)
	if err == nil || !strings.Contains(err.Error(), "a home, or above one") {
		t.Fatalf("a data directory linked to HOME = %v, want a refusal", err)
	}
}

func TestCredentialTableHidesADanglingOpenCodeDBLinkTarget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	base := resolvedTempDir(t)
	target := filepath.Join(base, "target")
	for name, want := range map[string]string{
		"oc.db":      target,
		"nowhere.db": filepath.Join(base, "missing", "deeper"),
	} {
		link := symlinkIn(t, filepath.Join(base, "link"), name, filepath.Join(want, "oc.db"), target)
		got, err := Inputs{ChildEnv: []string{"HOME=" + filepath.Join(base, "h"), "OPENCODE_DB=" + link}}.
			CredentialLocations(filepath.Join(base, "r"), false)
		if err != nil || !slices.Contains(got, want) {
			t.Errorf("%s: credential locations lack %s (%v):\n%s", name, want, err, strings.Join(got, "\n"))
		}
	}
}

func TestResolveDBDirFollowsTheKernelsPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	base := resolvedTempDir(t)
	y := filepath.Join(base, "y")
	b := symlinkIn(t, filepath.Join(base, "x"), "oc.db", filepath.Join(y, "oc.db"), y)
	a := symlinkIn(t, filepath.Join(base, "w"), "oc.db", b)
	disk := filepath.Join(base, "disk", "oc")
	symlinkIn(t, filepath.Join(base, "share"), "opencode", disk, disk, filepath.Join(base, "disk", "store"))
	symlinkIn(t, disk, "opencode.db", filepath.Join("..", "store", "opencode.db"))
	for path, want := range map[string]string{
		a: y,
		filepath.Join(base, "share", "opencode", "opencode.db"): filepath.Join(base, "disk", "store"),
	} {
		if got, err := ResolveDBDir(path); err != nil || got != want {
			t.Errorf("ResolveDBDir(%s) = %q, %v; want %q", path, got, err, want)
		}
	}
}

func TestResolveDBDirRefusesAChainPastTheHopLimit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	loop := filepath.Join(resolvedTempDir(t), "loop")
	if err := os.MkdirAll(loop, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range maxLinkHops + 1 {
		if err := os.Symlink(filepath.Join(loop, strconv.Itoa(i+1)), filepath.Join(loop, strconv.Itoa(i))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ResolveDBDir(filepath.Join(loop, "0")); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Errorf("a chain past the hop limit = %v, want a refusal", err)
	}
}

func resolvedTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func symlinkIn(t *testing.T, dir, name, target string, extra ...string) string {
	t.Helper()
	for _, d := range append([]string{dir}, extra...) {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(dir, name)
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	return link
}

func TestResolvePathWalksAsTheKernelDoes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	base := resolvedTempDir(t)
	sep := string(filepath.Separator)
	for _, dir := range []string{"external/nested", "configured", "real", "chain"} {
		mustMkdirAll(t, filepath.Join(base, filepath.FromSlash(dir)))
	}
	writeFile(t, filepath.Join(base, "real", "f"))
	writeFile(t, filepath.Join(base, "file"))
	link(t, filepath.Join("..", "external", "nested"), filepath.Join(base, "configured", "jump"))
	link(t, "jump/../oc.db", filepath.Join(base, "configured", "db"))
	link(t, filepath.Join(base, "missing", "external", "data"), filepath.Join(base, "share"))
	link(t, "../real/f", filepath.Join(base, "chain", "rel"))
	link(t, filepath.Join(base, "chain", "rel"), filepath.Join(base, "chain", "abs"))
	link(t, "l2", filepath.Join(base, "l1"))
	link(t, "l1", filepath.Join(base, "l2"))
	for path, want := range map[string]string{
		filepath.Join(base, "configured", "db"):                                            filepath.Join(base, "external", "oc.db"),
		filepath.Join(base, "share", "opencode", "opencode.db"):                            filepath.Join(base, "missing", "external", "data", "opencode", "opencode.db"),
		filepath.Join(base, "chain", "abs"):                                                filepath.Join(base, "real", "f"),
		base + sep + "configured" + sep + "jump" + sep + ".." + sep + "nested" + sep + "x": filepath.Join(base, "external", "nested", "x"),
	} {
		if got, err := ResolvePath(path); err != nil || got != want {
			t.Errorf("ResolvePath(%s) = %q, %v; want %q", path, got, err, want)
		}
	}
	assertRefused(t, filepath.Join(base, "l1"), filepath.Join(base, "file", "x"),
		base+sep+"gone"+sep+".."+sep+".."+sep+"x", base+sep+"gone"+sep+"x"+sep+".."+sep+"y")
}

func TestCredentialResolutionRefusesUncertainLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	for _, tc := range []struct{ name, target, reason string }{
		{"missing tail", "missing/../jump/../oc.db", "steps out of a directory that does not exist yet"},
		{"empty target", "", "has an empty target"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkUncertainLink(t, tc.target, tc.reason)
		})
	}
}

func checkUncertainLink(t *testing.T, target, reason string) {
	t.Helper()
	if target == "" && runtime.GOOS != "darwin" {
		t.Skip("empty symlinks need a filesystem that can create them")
	}
	base := resolvedTempDir(t)
	mustMkdirAll(t, filepath.Join(base, "external", "nested"))
	link(t, "external/nested", filepath.Join(base, "jump"))
	db := filepath.Join(base, "db")
	link(t, target, db)
	in := Inputs{ChildEnv: []string{"HOME=" + filepath.Join(base, "home"), "OPENCODE_DB=" + db}}
	_, err := in.CredentialLocations(filepath.Join(base, "repo"), true)
	if err == nil || !strings.Contains(err.Error(), "OPENCODE_DB") || !strings.Contains(err.Error(), reason) {
		t.Errorf("CredentialLocations = %v, want OPENCODE_DB refusal containing %q", err, reason)
	}
}

func assertRefused(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if got, err := ResolvePath(path); err == nil {
			t.Errorf("ResolvePath(%s) = %q, want a refusal", path, got)
		}
	}
}

func TestResolvePathMatchesEvalSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	for seed := range uint64(40) {
		rng := &splitmix{state: seed}
		base := resolvedTempDir(t)
		randomTree(t, rng, base)
		nested := filepath.Join(base, "db", strconv.Itoa(rng.intN(1000)))
		mustMkdirAll(t, nested)
		writeFile(t, filepath.Join(base, "db", "leaf"))
		link(t, nested, filepath.Join(base, "jump"))
		assertOperatorDBResolvesLikeKernel(t, seed, base+"/jump/../leaf", base)
		for range 25 {
			assertResolvesLikeKernel(t, seed, randomWalk(rng, base))
		}
	}
}

func assertOperatorDBResolvesLikeKernel(t *testing.T, seed uint64, path, base string) {
	t.Helper()
	want, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	in := Inputs{ChildEnv: []string{"HOME=" + filepath.Join(base, "home"), "OPENCODE_DB=" + path}}
	got, err := in.CredentialLocations(filepath.Join(base, "repo"), false)
	if err != nil || !slices.Contains(got, filepath.Dir(want)) {
		t.Errorf("seed %d: OPENCODE_DB=%q: missing %q in %q (%v)", seed, path, filepath.Dir(want), got, err)
	}
}

func assertResolvesLikeKernel(t *testing.T, seed uint64, path string) {
	t.Helper()
	want, err := filepath.EvalSymlinks(path)
	if err != nil {
		return
	}
	if got, err := ResolvePath(path); err != nil || got != want {
		t.Fatalf("seed %d: ResolvePath(%s) = %q, %v; EvalSymlinks = %q", seed, path, got, err, want)
	}
}

type splitmix struct{ state uint64 }

func (r *splitmix) intN(n int) int {
	r.state += 0x9e3779b97f4a7c15
	z := r.state
	z = (z ^ z>>30) * 0xbf58476d1ce4e5b9
	z = (z ^ z>>27) * 0x94d049bb133111eb
	return int((z ^ z>>31) % uint64(n))
}

func randomTree(t *testing.T, rng *splitmix, base string) {
	t.Helper()
	dirs := []string{base}
	for i := range 8 {
		dirs = append(dirs, filepath.Join(dirs[rng.intN(len(dirs))], "d"+strconv.Itoa(i)))
		mustMkdirAll(t, dirs[len(dirs)-1])
	}
	for _, dir := range dirs {
		writeFile(t, filepath.Join(dir, "leaf"))
	}
	for i := range 8 {
		at, to := dirs[rng.intN(len(dirs))], dirs[rng.intN(len(dirs))]
		target := to
		if rel, err := filepath.Rel(at, to); err == nil && rng.intN(2) == 0 {
			target = rel
		}
		link(t, target, filepath.Join(at, "l"+strconv.Itoa(i)))
	}
}

func randomWalk(rng *splitmix, base string) string {
	path := base
	for range rng.intN(6) + 1 {
		choices, ok := walkChoices(path, base)
		if !ok {
			break
		}
		path += string(filepath.Separator) + choices[rng.intN(len(choices))]
	}
	return path + string(filepath.Separator) + "leaf"
}

func walkChoices(path, base string) ([]string, bool) {
	at, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, false
	}
	entries, err := os.ReadDir(at)
	if err != nil {
		return nil, false
	}
	choices := []string{"."}
	if at != base {
		choices = append(choices, "..")
	}
	for _, e := range entries {
		if e.Name() != "leaf" {
			choices = append(choices, e.Name())
		}
	}
	return choices, true
}

func mustMkdirAll(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func link(t *testing.T, target, at string) {
	t.Helper()
	if err := os.Symlink(target, at); err != nil {
		t.Fatal(err)
	}
}

func TestCredentialLocationsRefusesUnrepresentablePathsFirst(t *testing.T) {
	base := t.TempDir()
	h := filepath.Join(base, "h")
	for name, env := range map[string][]string{
		"home":        {"HOME=" + h + "\n"},
		"data root":   {"HOME=" + h, "XDG_DATA_HOME=" + filepath.Join(base, "da\nta")},
		"opencode db": {"HOME=" + h, "OPENCODE_DB=" + filepath.Join(base, "d\tb", "oc.db")},
	} {
		_, err := Inputs{ChildEnv: env}.CredentialLocations(filepath.Join(base, "r"), false)
		if err == nil || !strings.Contains(err.Error(), "control character") {
			t.Errorf("%s: CredentialLocations = %v, want the control-character refusal", name, err)
		}
	}
}

func TestCredentialMountsMountALinkAtItsTarget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	base := resolvedTempDir(t)
	target := filepath.Join(base, "target")
	mustMkdirAll(t, target)
	link(t, target, filepath.Join(base, "link"))
	got := CredentialMounts([]string{filepath.Join(base, "link"), target})
	if len(got) != 1 || got[0].Dest != target || !got[0].Dir {
		t.Errorf("mounts = %+v, want one directory mount at %s", got, target)
	}
}

func TestCredentialMountsCoverANestedStoreOnce(t *testing.T) {
	t.Parallel()
	base := resolvedTempDir(t)
	outer := filepath.Join(base, "secrets")
	inner, file := filepath.Join(outer, "child"), filepath.Join(outer, "child", "token")
	sibling := filepath.Join(base, "secrets-other")
	mustMkdirAll(t, inner)
	mustMkdirAll(t, sibling)
	if err := os.WriteFile(file, []byte("t"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := CredentialMounts([]string{file, inner, sibling, outer})
	want := []Mount{{Dest: sibling, Dir: true}, {Dest: outer, Dir: true}}
	if !slices.Equal(got, want) {
		t.Errorf("mounts = %v, want %v", got, want)
	}
}

func TestSeatbeltRefusesALiteralThatMacOSCannotRead(t *testing.T) {
	t.Parallel()
	longest := "/" + strings.Repeat("a", maxSeatbeltLiteral-2) + `"`
	if _, err := SeatbeltLiteral(longest); err != nil {
		t.Errorf("%d bytes, an escape not counted, refused: %v", len(longest), err)
	}
	if got, err := SeatbeltLiteral(longest + "b"); err == nil || !strings.Contains(err.Error(), "/aaaa") {
		t.Errorf("SeatbeltLiteral of %d bytes = %d bytes, %v; want a refusal with the path", len(longest)+1, len(got), err)
	}
	dotted := "/" + strings.Repeat("a.", 400)
	var b strings.Builder
	err := SeatbeltRegex(&b, "deny file-read*", dotted, "$")
	if err == nil || b.Len() != 0 || !strings.Contains(err.Error(), "/a.a.a") {
		t.Errorf("SeatbeltRegex of an expression over the limit = %v, %q; want a refusal with the path as it is", err, b.String())
	}
}
