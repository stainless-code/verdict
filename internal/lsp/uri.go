package lsp

import (
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/stainless-code/verdict/internal/core/query"
	"github.com/stainless-code/verdict/internal/untrusted"
)

const (
	schemeFile    = "file"
	hostLocal     = "localhost"
	uriPrefix     = "file://"
	slash         = "/"
	uncPrefix     = "//"
	dotDot        = ".."
	driveSepIndex = 1
	driveRootLen  = 3
)

type uriError string

func (e uriError) Error() string { return string(e) }

const (
	errUnsupportedURI uriError = "unsupported URI"
	errOutsideRoot    uriError = "URI outside every served root"
)

type servedRoot struct {
	ID       string
	Path     string
	slash    string
	host     string
	physical string
	windows  bool
}

func newServedRoot(abs string, windows bool) servedRoot {
	clean := abs
	if windows {
		clean = strings.ReplaceAll(clean, `\`, slash)
	}
	root := servedRoot{ID: query.RootID(abs), Path: abs, windows: windows}
	if windows && strings.HasPrefix(clean, uncPrefix) {
		rest := strings.TrimPrefix(clean, uncPrefix)
		host, tail, _ := strings.Cut(rest, slash)
		root.host = host
		root.slash = path.Clean(slash + tail)
		return root
	}
	clean = path.Clean(clean)
	if windows && hasDrive(clean) {
		clean = strings.ToUpper(clean[:1]) + clean[1:]
	}
	root.slash = clean
	return root
}

func hasDrive(p string) bool {
	return len(p) >= 2 && p[driveSepIndex] == ':' && isASCIILetter(p[0])
}

func isASCIILetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func (r *servedRoot) relFromURI(raw string) (string, error) {
	u, err := parseFileURI(raw)
	if err != nil {
		return "", err
	}
	if !r.ownsHost(u.Host) {
		return "", errOutsideRoot
	}
	return r.relFromPath(u.Path)
}

func parseFileURI(raw string) (*url.URL, error) {
	if !cleanText(raw) {
		return nil, errUnsupportedURI
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, schemeFile) || u.Opaque != "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" || !cleanText(u.Path) {
		return nil, errUnsupportedURI
	}
	return u, nil
}

func (r *servedRoot) ownsHost(host string) bool {
	if host == "" || strings.EqualFold(host, hostLocal) {
		return r.host == ""
	}
	return r.host != "" && strings.EqualFold(host, r.host)
}

func (r *servedRoot) relFromPath(p string) (string, error) {
	p = r.osForm(p)
	if !r.absolute(p) {
		return "", errUnsupportedURI
	}
	return r.relUnder(r.slash, path.Clean(p))
}

func (r *servedRoot) relUnder(base, p string) (string, error) {
	prefix := strings.TrimSuffix(base, slash) + slash
	if len(p) <= len(prefix) || !r.samePrefix(p[:len(prefix)], prefix) {
		return "", errOutsideRoot
	}
	rel := p[len(prefix):]
	if confineRel(rel) != nil {
		return "", errOutsideRoot
	}
	return rel, nil
}

func (r *servedRoot) relFromPhysical(phys string) (string, error) {
	if r.physical == "" || phys == "" || r.host != "" {
		return "", errOutsideRoot
	}
	return r.relUnder(r.physical, phys)
}

func (r *servedRoot) osForm(p string) string {
	if !r.windows {
		return p
	}
	p = strings.ReplaceAll(p, `\`, slash)
	if strings.HasPrefix(p, slash) && hasDrive(p[1:]) {
		return p[1:]
	}
	return p
}

func (r *servedRoot) absolute(p string) bool {
	if r.windows && r.host == "" {
		return hasDrive(p) && len(p) >= driveRootLen && p[driveRootLen-1] == '/'
	}
	return strings.HasPrefix(p, slash)
}

func (r *servedRoot) samePrefix(got, want string) bool {
	if r.windows {
		return strings.EqualFold(got, want)
	}
	return got == want
}

func (r *servedRoot) uriFor(rel string) string {
	full := strings.TrimSuffix(r.slash, slash) + slash + rel
	switch {
	case r.host != "":
		return uriPrefix + r.host + untrusted.EscapeURLPath(full)
	case r.windows:
		return uriPrefix + slash + untrusted.EscapeURLPath(full)
	default:
		return uriPrefix + untrusted.EscapeURLPath(full)
	}
}

func (r *servedRoot) pathKey(rel string) string {
	if r.windows {
		return strings.ToLower(rel)
	}
	return rel
}

func confineRel(rel string) error {
	switch {
	case rel == "", rel == ".", !cleanText(rel):
		return errOutsideRoot
	case strings.HasPrefix(rel, slash), strings.ContainsRune(rel, '\\'), hasDrive(rel):
		return errOutsideRoot
	case path.Clean(rel) != rel:
		return errOutsideRoot
	}
	if slices.Contains(strings.Split(rel, slash), dotDot) {
		return errOutsideRoot
	}
	return nil
}

func cleanText(s string) bool {
	if !utf8.ValidString(s) || strings.TrimSpace(s) != s {
		return false
	}
	for _, c := range s {
		if unicode.IsControl(c) {
			return false
		}
	}
	return true
}

func osRoot(root string) string {
	abs, err := filepath.Abs(root)
	if err != nil {
		return filepath.Clean(root)
	}
	return abs
}

func (r *servedRoot) fileKey(rel string) string {
	return pathIdentity(r.host, strings.TrimSuffix(r.slash, slash)+slash+rel, r.windows)
}

func pathIdentity(host, p string, windows bool) string {
	if host != "" {
		p = uncPrefix + host + p
	}
	if windows {
		return strings.ToLower(p)
	}
	return p
}

func absFromURI(raw string, windows bool) (host, p string, err error) {
	u, err := parseFileURI(raw)
	if err != nil {
		return "", "", err
	}
	if u.Host != "" && !strings.EqualFold(u.Host, hostLocal) {
		if !windows {
			return "", "", errOutsideRoot
		}
		host = u.Host
	}
	probe := servedRoot{windows: windows, host: host}
	p = probe.osForm(u.Path)
	if !probe.absolute(p) {
		return "", "", errUnsupportedURI
	}
	return host, path.Clean(p), nil
}

func osPathFromURI(raw string, windows bool) (string, error) {
	host, p, err := absFromURI(raw, windows)
	if err != nil {
		return "", err
	}
	if host != "" {
		p = uncPrefix + host + p
	}
	return filepath.FromSlash(p), nil
}

func slashForm(p string, windows bool) string {
	if windows {
		p = strings.ReplaceAll(p, `\`, slash)
	}
	p = path.Clean(p)
	if windows && hasDrive(p) {
		p = strings.ToUpper(p[:1]) + p[1:]
	}
	return p
}

func physicalPath(p string, windows bool, eval func(string) (string, error)) (string, bool) {
	cur, rest := slashForm(p, windows), ""
	for {
		if resolved, err := eval(evalProbe(cur, windows)); err == nil {
			return slashForm(path.Join(slashForm(resolved, windows), rest), windows), true
		}
		parent := path.Dir(cur)
		if parent == cur || parent == "." {
			return "", false
		}
		rest = path.Join(path.Base(cur), rest)
		cur = parent
	}
}

// evalProbe is the spelling eval receives: `C:` alone is drive-relative on
// Windows, so the drive root is probed as `C:/`.
func evalProbe(cur string, windows bool) string {
	if windows && len(cur) == 2 && hasDrive(cur) {
		return cur + slash
	}
	return cur
}

func evalOS(p string) (string, error) {
	resolved, err := filepath.EvalSymlinks(filepath.FromSlash(p))
	if err != nil {
		return "", &ioError{op: "resolve path", err: err}
	}
	return resolved, nil
}
