package run

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/storepath"
)

// Every review launch of a row with ephemeral state — whether verdict's OS
// sandbox wraps it, its own sandbox does, or neither — points each variable
// at a throwaway home in its private TMPDIR, seeded with no-follow copies of
// the few files the row names (its login, its model configuration), so
// nothing the review writes there outlives the launch, and nothing outside
// those copies is loaded from the real one.

// seedCap bounds one seed file, and seedMode is its copy's mode: a login,
// the owner's alone.
const (
	seedCap  = 1 << 20
	seedMode = 0o600
)

// ephemeralEnv makes the row's ephemeral homes under tmp, seeds them from the
// real directories env names (an absolute relocation value, else the
// home-relative default), and returns the environment pointing at them, with
// a warning for each login database it could not read. A real directory
// reached through a symlink, a relocation that is unsafe as a state root, a
// directory on the way to a seed that is a link or not a directory, a seed,
// login database, or database log that is a link, not a regular file, or hard
// linked, or an oversized seed refuses the launch with a [seedPathError]; a
// missing directory, seed, or database is left out.
func ephemeralEnv(def *agentcatalog.Launch, env []string, tmp string) (homes, warnings []string, err error) {
	if len(def.StateEphemeral) == 0 {
		return nil, nil, nil
	}
	home, ok := hostsandbox.Home(env)
	if !ok || !filepath.IsAbs(home) {
		return nil, nil, seedPathErrorf("HOME is unset or relative, so %s's real home cannot be named: "+
			"set HOME to your home directory", def.Name)
	}
	homes = make([]string, 0, len(def.StateEphemeral))
	for _, v := range def.StateEphemeral {
		entries, warning, err := makeHome(def.Name, v, home, env, tmp)
		if err != nil {
			return nil, nil, err
		}
		homes = append(homes, entries...)
		warnings = appendWarning(warnings, warning)
	}
	return homes, warnings, nil
}

// appendWarning appends a warning that is not empty.
func appendWarning(warnings []string, w string) []string {
	if w == "" {
		return warnings
	}
	return append(warnings, w)
}

// makeHome makes one variable's throwaway home under tmp, seeds it, and
// returns the entries pointing the launch at it.
func makeHome(name string, v agentcatalog.EphemeralVar, home string, env []string, tmp string,
) (entries []string, warning string, err error) {
	source, err := ephemeralSource(v, home, env)
	if err != nil {
		return nil, "", err
	}
	dir := filepath.Join(tmp, "home-"+strings.ToLower(v.Name))
	if err := storepath.MkdirAll(dir, viewDirMode); err != nil {
		return nil, "", jq.Sealed("make a throwaway home", err)
	}
	if err := seedHome(source, dir, v); err != nil {
		return nil, "", err
	}
	entries = []string{v.Name + inlineValue + dir}
	if v.LoginDB == nil {
		return entries, "", nil
	}
	entry, warning, err := seedLoginDB(name, v.LoginDB, source, dir, env)
	if err != nil {
		return nil, "", err
	}
	return append(entries, entry), warning, nil
}

// ephemeralSource names the real directory a variable's home is seeded from
// and checks it as state: a relocation root that is a link, the filesystem
// root, HOME, or an ancestor of HOME refuses, and so does a path with a
// symlink between it and its base. Every refusal is a [seedPathError].
func ephemeralSource(v agentcatalog.EphemeralVar, home string, env []string) (statePath, error) {
	home, err := hostsandbox.ResolvePath(home)
	if err != nil {
		return statePath{}, seedPathErrorf("HOME cannot be resolved: %v", err)
	}
	s := statePath{path: home + string(filepath.Separator) + filepath.FromSlash(v.Root), base: home}
	if value := hostsandbox.EnvLookup(env, v.Name); filepath.IsAbs(value) {
		resolved, err := resolveStateRoot(value)
		if _, linked := errors.AsType[*stateLinkError](err); linked {
			return statePath{}, unsafeRelocation(v.Name, value)
		}
		if err != nil {
			return statePath{}, seedPathErrorf("%s cannot be resolved: %v", v.Name, err)
		}
		s = statePath{path: resolved, base: resolved, relocated: true}
	}
	if err := checkBase(s, hostsandbox.ExpandRealpaths([]string{home})); err != nil {
		return s, seedPathErrorf("%v", err)
	}
	return s, linkFreeSource(v.Name, s)
}

// seedHome copies each seed below the real directory into the throwaway
// home, each opened as [openSeed] opens it.
func seedHome(source statePath, dir string, v agentcatalog.EphemeralVar) error {
	root, err := openSource(source)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return nameSource(source.path, err)
	}
	defer func() { _ = root.Close() }()
	for _, rel := range v.Seed {
		raw, err := readSeed(root, filepath.FromSlash(rel))
		if err != nil {
			return nameSeed(filepath.Join(source.path, filepath.FromSlash(rel)), err)
		}
		if err := writeSeed(filepath.Join(dir, filepath.FromSlash(rel)), rel, raw, v.SeedKeys[rel]); err != nil {
			return err
		}
	}
	return nil
}

// errSeedLinked, errSeedIrregular and errSeedHardLinked are a file seeding
// reads being a link, sighted before or after its open, another kind of file,
// or one of several names; errSeedOversized one too large to be a login or a
// configuration. The caller that knows which file turns them into its
// [seedPathError].
var (
	errSeedLinked     = errors.New("is a link")
	errSeedIrregular  = errors.New("not a regular file")
	errSeedHardLinked = errors.New("has another hard link")
	errSeedOversized  = errors.New("larger than a login or configuration file")
)

// specialModes are the file types that are never a seed, refused from the
// lstat: opening a socket fails with an error of its own.
const specialModes = fs.ModeDir | fs.ModeNamedPipe | fs.ModeSocket | fs.ModeDevice | fs.ModeCharDevice

// errSeedChanged is a file or directory replaced by another of its kind
// between its lstat and its open — an atomic rename, not a link — which
// [retrying] retries.
var errSeedChanged = errors.New("changed while it was being opened")

// writeSeed writes one seed's bytes to dst, keeping only keys of a JSON seed
// when the row names them; a missing seed, or a JSON one that is not an
// object, is left out.
func writeSeed(dst, rel string, raw []byte, keys []string) error {
	if raw != nil && keys != nil {
		raw = filterSeed(rel, raw, keys)
	}
	if raw == nil {
		return nil
	}
	if err := storepath.MkdirAll(filepath.Dir(dst), viewDirMode); err != nil {
		return jq.Sealed("make a throwaway home", err)
	}
	// dst is a catalog-cited seed joined under the launch's own TMPDIR.
	if err := os.WriteFile(dst, raw, seedMode); err != nil {
		return jq.Sealed("seed a throwaway home", err)
	}
	return nil
}

// readSeed reads one seed below root, nil for a missing one: [openSeed] opens
// it without following a link, and it holds at most seedCap bytes.
func readSeed(root *os.Root, rel string) ([]byte, error) {
	f, err := openSeed(root, rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, seedCap+1))
	switch {
	case err != nil:
		return nil, jq.Sealed("read", err)
	case len(raw) > seedCap:
		return nil, errSeedOversized //nolint:wrapcheck // the caller names the seed
	}
	return raw, nil
}

// seedStepOpening runs between a step's lstat and its open, where a swap
// lands. It is a seam only because a test cannot otherwise stage one there;
// nothing else may replace it.
var seedStepOpening = func(string) {}

// openSource opens the directory s a home is seeded from, its base and every
// level below it pinned as [openDir] pins them; [fs.ErrNotExist] when it is
// not there. A directory another was renamed over while it was opened is
// opened again.
func openSource(s statePath) (*os.Root, error) {
	return retrying(func() (*os.Root, error) { return openSourceOnce(s) })
}

// openSourceOnce is one attempt of [openSource].
func openSourceOnce(s statePath) (*os.Root, error) {
	rel, err := filepath.Rel(s.base, s.path)
	if err != nil {
		return nil, jq.Sealed("name "+s.path+" below "+s.base, err)
	}
	// The trailing "." makes the open take the path as a directory, so it
	// never waits on a FIFO.
	base, err := pinDir(s.base,
		func() (fs.FileInfo, error) { return os.Lstat(s.base) },
		func() (*os.Root, error) { return os.OpenRoot(s.base + dirItself) })
	if err != nil {
		return nil, err
	}
	defer func() { _ = base.Close() }()
	return openDirs(base, rel)
}

// dirItself ends a path that must be opened as a directory.
const dirItself = string(filepath.Separator) + here

// openDirs opens the directory rel below root one pinned level at a time; the
// root it returns is the caller's to close.
func openDirs(root *os.Root, rel string) (*os.Root, error) {
	at, err := root.OpenRoot(here)
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller names the path
	}
	for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
		if part == here {
			continue
		}
		next, err := openDir(at, part)
		_ = at.Close()
		if err != nil {
			return nil, err
		}
		at = next
	}
	return at, nil
}

// openDir opens the directory name below root, pinned.
func openDir(root *os.Root, name string) (*os.Root, error) {
	return pinDir(filepath.Join(root.Name(), name),
		func() (fs.FileInfo, error) { return root.Lstat(name) },
		func() (*os.Root, error) { return root.OpenRoot(name + dirItself) })
}

// pinDir opens the directory at path as the one its lstat names: [os.Root]
// follows a link that stays inside it, so identity is what refuses a link
// swapped in after the check. Missing is [fs.ErrNotExist]; a link or another
// kind of file is a [seedPathError]; another directory renamed over it, or one
// moved away before the open, is errSeedChanged.
func pinDir(path string, lstat func() (fs.FileInfo, error), open func() (*os.Root, error)) (*os.Root, error) {
	before, err := lstat()
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, fs.ErrNotExist
	case err != nil:
		return nil, jq.NewErrf("%s cannot be inspected: %v", path, err)
	case !before.IsDir():
		return nil, unsafeDirectory(path, before.Mode())
	}
	seedStepOpening(path)
	dir, openErr := open()
	if openErr == nil {
		var opened fs.FileInfo
		if opened, openErr = dir.Stat(here); openErr == nil && stillNames(lstat, before, opened) {
			return dir, nil
		}
		_ = dir.Close()
	}
	return nil, unpinned(path, lstat, openErr)
}

// unpinned says why the directory at path did not open as the one first seen.
func unpinned(path string, lstat func() (fs.FileInfo, error), openErr error) error {
	now, err := lstat()
	switch {
	case err == nil && !now.IsDir():
		return unsafeDirectory(path, now.Mode())
	case openErr != nil && !errors.Is(openErr, fs.ErrNotExist):
		return openErr
	}
	return errSeedChanged //nolint:wrapcheck // the caller names the path
}

// openSeed opens one file below root as the login or configuration seeding
// reads, [fs.ErrNotExist] for a missing one: every directory on its way is
// pinned (openDirs), and the file a regular file with one name, opened without
// following a link. One the agent CLI rewrote while it was opened is retried,
// so a token refresh is not mistaken for a swap.
func openSeed(root *os.Root, rel string) (*os.File, error) {
	return retrying(func() (*os.File, error) {
		dir, err := openDirs(root, filepath.Dir(rel))
		if err != nil {
			return nil, err
		}
		defer func() { _ = dir.Close() }()
		return openSeedLeaf(dir, filepath.Base(rel))
	})
}

// seedOpenAttempts bounds the retries of a seed or a directory rewritten while
// it is opened: the agent's next rename leaves it stable for the attempt after.
const seedOpenAttempts = 3

// retrying runs one open until it stops reporting a rewrite.
func retrying[T any](open func() (T, error)) (T, error) {
	for range seedOpenAttempts {
		if got, err := open(); !errors.Is(err, errSeedChanged) {
			return got, err
		}
	}
	var none T
	return none, errSeedChanged //nolint:wrapcheck // names the seed, which the caller prefixes
}

// sameAsSeen matches an opened seed or directory to the lstat before its open:
// the one seen, not another the agent CLI renamed over it. It is a seam only
// because a test cannot stage that rename inside the open window, nor make a
// filesystem reuse an inode number; nothing else may replace it.
var sameAsSeen = os.SameFile

// stillNames reports whether opened is the one first seen and still what lstat
// names, not a link. The first match alone proves little, as nothing held what
// was seen: a file made since may have its inode number. opened is held, so
// what has its number now is it.
func stillNames(lstat func() (fs.FileInfo, error), seen, opened fs.FileInfo) bool {
	now, err := lstat()
	return err == nil && sameAsSeen(seen, opened) && hostsandbox.SameFile(now, opened)
}

// openSeedLeaf lstat's the seed, opens it without following a link, and proves
// the descriptor is the file that was lstat'd and has no other name: a hard
// link is another file, a private key say, under the seed's. The leaf's lstat
// comes first because [os.Root] resolves a relative link inside the root before
// the open's O_NOFOLLOW check, which would let a seed linked to a sibling read
// as that sibling; every later step re-reads the leaf, so a link swapped in
// during the open is refused rather than followed, and a regular file renamed
// over it is a rewrite to retry.
func openSeedLeaf(root *os.Root, rel string) (*os.File, error) {
	before, err := root.Lstat(rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, fs.ErrNotExist
	case err != nil:
		return nil, err //nolint:wrapcheck // the caller names the seed
	case before.Mode()&fs.ModeSymlink != 0:
		return nil, errSeedLinked //nolint:wrapcheck // the caller names the seed
	case before.Mode()&specialModes != 0:
		return nil, errSeedIrregular //nolint:wrapcheck // as above
	}
	seedStepOpening(filepath.Join(root.Name(), rel))
	f, err := readcommon.OpenNoFollowIn(root, rel)
	if err != nil {
		return nil, swappedSeed(root, rel, before, err)
	}
	info, err := f.Stat()
	switch {
	case err != nil || !info.Mode().IsRegular():
		err = errSeedIrregular
	case !stillNames(func() (fs.FileInfo, error) { return root.Lstat(rel) }, before, info):
		err = swappedSeed(root, rel, before, errSeedChanged)
	case readcommon.OpenedHasHardLinks(f, info):
		err = errSeedHardLinked
	default:
		return f, nil
	}
	_ = f.Close()
	return nil, err
}

// swappedSeed reports what a leaf that is not the file its lstat named is now:
// a link earns the seed's own refusal; a different regular file, or an open
// that found the name changing under it, is the rewrite [openSeed] retries;
// and any other failure keeps its error.
func swappedSeed(root *os.Root, rel string, before fs.FileInfo, err error) error {
	info, lerr := root.Lstat(rel)
	switch {
	case lerr == nil && info.Mode()&fs.ModeSymlink != 0:
		return errSeedLinked //nolint:wrapcheck // the caller names the seed
	case errors.Is(err, readcommon.ErrSymlinkPath):
		return errSeedChanged //nolint:wrapcheck // as above
	// Nothing holds before. A new file with its number is only not retried:
	// err still refuses the seed.
	case lerr == nil && info.Mode().IsRegular() && !os.SameFile(before, info):
		return errSeedChanged //nolint:wrapcheck // as above
	}
	return err
}

// filterSeed keeps only the allowed keys of a JSON or TOML seed, by its
// extension.
func filterSeed(rel string, raw []byte, keys []string) []byte {
	if strings.HasSuffix(rel, ".toml") {
		return keepTOMLKeys(raw, keys)
	}
	return keepKeys(raw, keys)
}

// tomlOther marks a TOML table no allowed key lives in.
const tomlOther = "-"

// keepTOMLKeys keeps only the allowed lines of a TOML configuration: a bare
// `key = value` at the top level whose key is in keys, and in each
// [<table>.<id>] table a bare key listed as "<table>.*.<key>". Every other
// table (MCP servers, profiles, features, projects, hooks), array table,
// dotted or quoted key, comment, and value that does not end on its line is
// dropped, so nothing the allowlist does not name reaches the copy.
func keepTOMLKeys(raw []byte, keys []string) []byte {
	var out strings.Builder
	table := ""
	var scan tomlScan
	for line := range strings.Lines(string(raw)) {
		trimmed := strings.TrimSpace(line)
		if scan.open() {
			scan.read(trimmed)
			continue
		}
		if value, ok := tomlValue(trimmed); ok {
			scan.read(value)
		}
		// The line that opens a running value goes with it, key and all.
		if scan.open() {
			continue
		}
		var kept string
		kept, table = tomlLine(trimmed, table, keys)
		out.WriteString(kept)
	}
	return []byte(strings.TrimPrefix(out.String(), newline))
}

// tomlValue is what follows the `=` of a key line: the first one outside a
// quoted key. A table header and a comment hold none.
func tomlValue(line string) (string, bool) {
	if strings.HasPrefix(line, tomlArrayOpen) {
		return "", false
	}
	var key tomlScan
	for i := 0; i < len(line); {
		switch {
		case key.quote != "":
			i += key.inString(line[i:])
		case line[i] == '#':
			return "", false
		case line[i] == '=':
			return line[i+1:], true
		default:
			i += key.outside(line[i:])
		}
	}
	return "", false
}

// tomlScan follows one value to its end, because every line before that end
// is content: a header or allowed key spelled there must never be read as
// configuration.
type tomlScan struct {
	quote string // delimiter of the open string, "" outside one
	nest  string // openers of the open arrays and inline tables
	// broken records a one-line string that ran off its line, or a closer with
	// no opener of its own. The file is not TOML from there on, so nothing
	// after it is trusted.
	broken bool
}

func (s *tomlScan) open() bool { return s.broken || s.quote != "" || s.nest != "" }

func (s *tomlScan) read(text string) {
	for i := 0; i < len(text) && !s.broken; {
		switch {
		case s.quote != "":
			i += s.inString(text[i:])
		case text[i] == '#':
			i = len(text)
		default:
			i += s.outside(text[i:])
		}
	}
	s.broken = s.broken || len(s.quote) == 1
}

// outside consumes one token that is not in a string, returning its length.
func (s *tomlScan) outside(rest string) int {
	switch rest[0] {
	case '"', '\'':
		s.quote = rest[:1]
		if multi := strings.Repeat(s.quote, len(tomlBasicML)); strings.HasPrefix(rest, multi) {
			s.quote = multi
		}
		return len(s.quote)
	case '[', '{':
		s.nest += rest[:1]
	case ']':
		s.close("[")
	case '}':
		s.close("{")
	}
	return 1
}

// close ends the innermost array or inline table, which opener must have begun.
func (s *tomlScan) close(opener string) {
	nest, ok := strings.CutSuffix(s.nest, opener)
	s.nest, s.broken = nest, s.broken || !ok
}

// inString consumes one step of the open string, returning its length: an
// escape and the byte it escapes, the closing delimiter, or one byte of
// content.
func (s *tomlScan) inString(rest string) int {
	if rest[0] == '\\' && s.quote[0] == '"' {
		return len(`\"`)
	}
	if !strings.HasPrefix(rest, s.quote) {
		return 1
	}
	n := len(s.quote)
	// A multi-line string may end in up to two quotes of its own.
	for n > 1 && n < len(tomlBasicML)+2 && n < len(rest) && rest[n] == rest[0] {
		n++
	}
	s.quote = ""
	return n
}

const (
	tomlBasicML   = `"""`
	tomlLiteralML = `'''`
	tomlArrayOpen = "["
)

// newline ends each kept TOML line.
const newline = "\n"

// tomlLine is what one trimmed line keeps, and the table it leaves open: a
// header the allowlist reaches is kept (after a blank line), an allowed key
// line is kept, and everything else is dropped.
func tomlLine(t, table string, keys []string) (kept, next string) {
	switch {
	case t == "" || strings.HasPrefix(t, "#"):
		return "", table
	case strings.HasPrefix(t, tomlArrayOpen):
		if next = tomlTable(t, keys); next != tomlOther {
			return newline + t + newline, next
		}
		return "", next
	}
	if line, ok := tomlKeyLine(t, table, keys); ok {
		return line + newline, table
	}
	return "", table
}

// tomlTable is the allowlist pattern a table header opens ("<table>.*"), or
// tomlOther when no allowed key lives in it: an array table, a header with
// anything after it, or a name that is not <table>.<bare id>.
func tomlTable(header string, keys []string) string {
	end := strings.IndexByte(header, ']')
	if strings.HasPrefix(header, "[[") || end < 0 || strings.TrimSpace(header[end+1:]) != "" {
		return tomlOther
	}
	parent, id, ok := strings.Cut(strings.TrimSpace(header[1:end]), ".")
	if !ok || !bareTOMLKey(parent) || !bareTOMLKey(id) ||
		!slices.ContainsFunc(keys, func(k string) bool { return strings.HasPrefix(k, parent+".*.") }) {
		return tomlOther
	}
	return parent + ".*"
}

// tomlKeyLine returns one `key = value` line when its bare key is allowed in
// the current table and its value ends on the line.
func tomlKeyLine(line, table string, keys []string) (string, bool) {
	if table == tomlOther {
		return "", false
	}
	key, value, ok := strings.Cut(line, "=")
	key, value = strings.TrimSpace(key), strings.TrimSpace(value)
	name := key
	if table != "" {
		name = table + "." + key
	}
	if !ok || !bareTOMLKey(key) || !oneLineTOMLValue(value) || !slices.Contains(keys, name) {
		return "", false
	}
	return key + " = " + value, true
}

// bareTOMLKey reports a TOML bare key: letters, digits, '_' and '-'.
func bareTOMLKey(key string) bool {
	return key != "" && strings.Trim(key, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") == ""
}

// oneLineTOMLValue reports a value that ends on its own line: not a
// multi-line string, and an array or inline table that closes there.
func oneLineTOMLValue(value string) bool {
	switch {
	case value == "", strings.HasPrefix(value, tomlBasicML), strings.HasPrefix(value, tomlLiteralML):
		return false
	case strings.HasPrefix(value, tomlArrayOpen):
		return strings.HasSuffix(value, "]")
	case strings.HasPrefix(value, "{"):
		return strings.HasSuffix(value, "}")
	}
	return true
}

// keepKeys keeps only the named top-level keys of a JSON object; nil when it
// is not one, so the copy is left out and the CLI starts from its defaults.
func keepKeys(raw []byte, keys []string) []byte {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	kept := make(map[string]json.RawMessage, len(keys))
	for _, k := range keys {
		if v, ok := doc[k]; ok {
			kept[k] = v
		}
	}
	out, err := jq.Marshal(kept)
	if err != nil {
		return nil
	}
	return out
}

// throwawayHomes points the row's ephemeral variables at their throwaway
// homes in the view's private TMPDIR, for every launch that starts a host
// process; a home that cannot be made refuses the launch.
func (st *state) throwawayHomes(def *agentcatalog.Launch, v *view, env []string) ([]string, error) {
	if st.box == nil {
		return env, nil
	}
	sourceEnv, err := absConfigHomes(st.childEnv())
	if err != nil {
		return nil, &core.StartError{Err: &policyError{err: err}}
	}
	homes, warnings, err := ephemeralEnv(def, sourceEnv, v.tmp)
	if err != nil {
		return nil, seedStart(err)
	}
	for _, w := range warnings {
		if !slices.Contains(st.warnings, w) {
			st.warn(w)
		}
	}
	return hostsandbox.OverrideEnv(env, homes), nil
}

// seedStart is the start failure a seeding error becomes: an unsafe seed path
// is returned as itself, so the command layer refuses it with its own code and
// hint, and every other failure is sealed here with the home that failed.
func seedStart(err error) error {
	if unsafe, ok := errors.AsType[*seedPathError](err); ok {
		return &core.StartError{Err: unsafe}
	}
	return &core.StartError{Err: jq.NewErrf("could not make its throwaway home (%v) — nothing ran", err)}
}
