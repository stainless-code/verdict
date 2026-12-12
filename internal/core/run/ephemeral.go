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

const (
	seedCap  = 1 << 20
	seedMode = 0o600
)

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

func appendWarning(warnings []string, w string) []string {
	if w == "" {
		return warnings
	}
	return append(warnings, w)
}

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

var (
	errSeedLinked     = errors.New("is a link")
	errSeedIrregular  = errors.New("not a regular file")
	errSeedHardLinked = errors.New("has another hard link")
	errSeedOversized  = errors.New("larger than a login or configuration file")
)

const specialModes = fs.ModeDir | fs.ModeNamedPipe | fs.ModeSocket | fs.ModeDevice | fs.ModeCharDevice

var errSeedChanged = errors.New("changed while it was being opened")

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
	if err := os.WriteFile(dst, raw, seedMode); err != nil {
		return jq.Sealed("seed a throwaway home", err)
	}
	return nil
}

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

var seedStepOpening = func(string) {}

func openSource(s statePath) (*os.Root, error) {
	return retrying(func() (*os.Root, error) { return openSourceOnce(s) })
}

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

const dirItself = string(filepath.Separator) + here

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

func openDir(root *os.Root, name string) (*os.Root, error) {
	return pinDir(filepath.Join(root.Name(), name),
		func() (fs.FileInfo, error) { return root.Lstat(name) },
		func() (*os.Root, error) { return root.OpenRoot(name + dirItself) })
}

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

const seedOpenAttempts = 3

func retrying[T any](open func() (T, error)) (T, error) {
	for range seedOpenAttempts {
		if got, err := open(); !errors.Is(err, errSeedChanged) {
			return got, err
		}
	}
	var none T
	return none, errSeedChanged //nolint:wrapcheck // names the seed, which the caller prefixes
}

var sameAsSeen = os.SameFile

func stillNames(lstat func() (fs.FileInfo, error), seen, opened fs.FileInfo) bool {
	now, err := lstat()
	return err == nil && sameAsSeen(seen, opened) && hostsandbox.SameFile(now, opened)
}

// [os.Root] resolves a relative link inside the root before the open's
// O_NOFOLLOW check, so the leaf is lstat'd first: a seed linked to a sibling
// would otherwise read as that sibling.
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

func swappedSeed(root *os.Root, rel string, before fs.FileInfo, err error) error {
	info, lerr := root.Lstat(rel)
	switch {
	case lerr == nil && info.Mode()&fs.ModeSymlink != 0:
		return errSeedLinked //nolint:wrapcheck // the caller names the seed
	case errors.Is(err, readcommon.ErrSymlinkPath):
		return errSeedChanged //nolint:wrapcheck // as above
	case lerr == nil && info.Mode().IsRegular() && !os.SameFile(before, info):
		return errSeedChanged //nolint:wrapcheck // as above
	}
	return err
}

func filterSeed(rel string, raw []byte, keys []string) []byte {
	if strings.HasSuffix(rel, ".toml") {
		return keepTOMLKeys(raw, keys)
	}
	return keepKeys(raw, keys)
}

const tomlOther = "-"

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
		if scan.open() {
			continue
		}
		var kept string
		kept, table = tomlLine(trimmed, table, keys)
		out.WriteString(kept)
	}
	return []byte(strings.TrimPrefix(out.String(), newline))
}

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

type tomlScan struct {
	quote  string
	nest   string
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

func (s *tomlScan) close(opener string) {
	nest, ok := strings.CutSuffix(s.nest, opener)
	s.nest, s.broken = nest, s.broken || !ok
}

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

const newline = "\n"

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

func bareTOMLKey(key string) bool {
	return key != "" && strings.Trim(key, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") == ""
}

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

func seedStart(err error) error {
	if unsafe, ok := errors.AsType[*seedPathError](err); ok {
		return &core.StartError{Err: unsafe}
	}
	return &core.StartError{Err: jq.NewErrf("could not make its throwaway home (%v) — nothing ran", err)}
}
