//go:build unix

package upgrade_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core/upgrade"
)

const (
	verdictPackage  = "@stainless-code/verdict"
	platformPackage = "@stainless-code/verdict-any"
	bystander       = "bystander"
)

// TestThePrintedCommandLeavesEverythingElseAlone installs verdict with a real
// package manager next to another package, runs the command verdict prints in a
// shell, and looks at what is left.
func TestThePrintedCommandLeavesEverythingElseAlone(t *testing.T) {
	registry := fakeRegistry(t)
	npmGlobal := func(prefix string) layout {
		return layout{manager: "npm", at: prefix, install: "npm install -g --prefix . " + verdictPackage + "@1.0.0 " + bystander}
	}
	workspace := layout{manager: "npm", files: map[string]string{
		"package.json":            `{"name":"all","private":true,"workspaces":["packages/*"],"dependencies":{"bystander":"1.0.0"}}`,
		"packages/a/package.json": `{"name":"a","version":"1.0.0"}`,
		"packages/b/package.json": `{"name":"b","version":"1.0.0","devDependencies":{"` + verdictPackage + `":"1.0.0"}}`,
	}, install: "npm install", named: "packages/b/package.json"}
	for name, l := range map[string]layout{
		"nvm":               npmGlobal(".nvm/versions/node/v26.0.0"),
		"fnm":               npmGlobal(".local/share/fnm/node-versions/v26.0.0/installation"),
		"mise":              npmGlobal(".local/share/mise/installs/node/26.0.0"),
		"asdf":              npmGlobal(".asdf/installs/nodejs/26.0.0"),
		"a prefix of yours": npmGlobal("my tools"),
		"a prefix somebody ran npm install in": {
			manager: "npm", at: "my tools", install: npmGlobal("").install,
			files: map[string]string{"lib/package.json": `{"dependencies":{"` + verdictPackage + `":"1.0.0"}}`},
		},
		"pnpm global": {manager: "pnpm", at: pnpmHome, install: "pnpm add -g " + verdictPackage + "@1.0.0 && pnpm add -g bystander@1.0.0"},
		"pnpm workspace": {manager: "pnpm", at: "all of it", files: map[string]string{
			"package.json":            `{"name":"all","private":true,"dependencies":{"bystander":"1.0.0"}}`,
			"pnpm-workspace.yaml":     "# ours\n # and more\n\ncatalog:\n  left: 1.0.0\npackages:\n  - \"apps/*\"\n  - '!packages/old'\n  - packages/* # all\n",
			"packages/b/package.json": `{"name":"b","version":"1.0.0","devDependencies":{"` + verdictPackage + `":"1.0.0"}}`,
		}, install: "pnpm install", named: "packages/b/package.json"},
		"npm project":   project("npm", "npm install"),
		"npm workspace": workspace,
		"pnpm project":  project("pnpm", "pnpm install"),
		"bun project":   project("bun", "bun install"),
	} {
		t.Run(name, func(t *testing.T) {
			checkBothCommands(t, l, registry)
		})
	}
}

func checkBothCommands(t *testing.T, l layout, registry string) {
	t.Helper()
	if _, err := exec.LookPath(l.manager); err != nil {
		t.Skip(l.manager + " is not installed")
	}
	checkPrintedCommand(t, l, false, registry)
	checkPrintedCommand(t, l, true, registry)
}

// pnpmHome is where the pnpm of this test keeps its global packages.
const pnpmHome = "pnpm-home"

type layout struct {
	files                map[string]string
	manager, at, install string
	named                string
}

func project(manager, install string) layout {
	return layout{manager: manager, at: "my app", install: install, named: "package.json", files: map[string]string{
		"package.json": `{"name":"app","version":"1.0.0","dependencies":{"bystander":"1.0.0"},"devDependencies":{"` +
			verdictPackage + `":"1.0.0"}}`,
	}}
}

func checkPrintedCommand(t *testing.T, l layout, removing bool, registry string) {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, l.at)
	for name, body := range l.files {
		writeAt(t, filepath.Join(dir, name), body)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	shell(t, home, dir, registry, l.install)
	req := baseRequest(t)
	req.Env["HOME"] = home
	req.Executable = installedBinary(t, dir)
	_, ref := upgrade.Run(t.Context(), &req)
	_, says, _ := strings.Cut(refusalText(ref), "; run: ")
	if removing {
		_, ref = upgrade.Uninstall(t.Context(), &req)
		_, says, _ = strings.Cut(refusalText(ref), "remove it with: ")
	}
	if says == "" {
		t.Fatalf("no command in %v", ref)
	}
	out := shell(t, home, home, registry, says)
	versions := installedVersions(t, dir)
	want := map[bool]string{false: "2.0.0", true: ""}[removing]
	if versions[bystander] != "1.0.0" || versions[verdictPackage] != want {
		t.Errorf("after %q:\n%s\nverdict %q, want %q; the other package %q, want 1.0.0",
			says, out, versions[verdictPackage], want, versions[bystander])
	}
	checkManifest(t, dir, l, removing)
}

// checkManifest finds verdict where the project had it, or nowhere.
func checkManifest(t *testing.T, dir string, l layout, removing bool) {
	t.Helper()
	if l.named == "" {
		return
	}
	raw, err := os.ReadFile(filepath.Join(dir, l.named))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if _, moved := m.Dependencies[verdictPackage]; moved || (m.DevDependencies[verdictPackage] == "") != removing {
		t.Errorf("removing %v: the manifest is now\n%s", removing, raw)
	}
}

// shell runs a line offline but for the registry of this test.
func shell(t *testing.T, home, dir, registry, line string) string {
	t.Helper()
	writeAt(t, filepath.Join(home, ".npmrc"), "registry="+registry+"\n")
	const nowhere = "http://127.0.0.1:9" // nothing but the registry of this test is asked
	cmd := exec.CommandContext(t.Context(), "sh", "-c", line)
	cmd.Dir = dir
	cmd.Env = []string{
		"HOME=" + home, "PNPM_HOME=" + filepath.Join(home, pnpmHome),
		"PATH=" + filepath.Join(home, pnpmHome, "bin") + ":" + os.Getenv("PATH"), "TMPDIR=" + os.TempDir(), "CI=true",
		"HTTP_PROXY=" + nowhere, "HTTPS_PROXY=" + nowhere, "http_proxy=" + nowhere, "https_proxy=" + nowhere,
		"NO_PROXY=127.0.0.1", "no_proxy=127.0.0.1",
		"npm_config_registry=" + registry, "pnpm_config_registry=" + registry, "BUN_CONFIG_REGISTRY=" + registry,
		"npm_config_cache=" + filepath.Join(home, ".cache-npm"),
		"npm_config_audit=false", "npm_config_fund=false", "npm_config_update_notifier=false",
		"npm_config_minimum_release_age=0", "pnpm_config_minimum_release_age=0", "XDG_DATA_HOME=" + filepath.Join(home, ".data"),
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", line, err, out)
	}
	return string(out)
}

func installedBinary(t *testing.T, dir string) string {
	t.Helper()
	found := ""
	walkPackages(t, dir, func(name, _, at string) {
		if name == platformPackage {
			found = filepath.Join(at, "bin", "verdict")
		}
	})
	resolved, err := filepath.EvalSymlinks(found)
	if err != nil {
		t.Fatalf("no binary below %s: %v", dir, err)
	}
	return resolved
}

var oldCopies = regexp.MustCompile(`/\.pnpm/|/\.bun/|/pnpm-home/store/`)

func installedVersions(t *testing.T, dir string) map[string]string {
	t.Helper()
	versions := map[string]string{}
	walkPackages(t, dir, func(name, version, at string) {
		// pnpm and bun keep an old version beside the link to the new one.
		if !oldCopies.MatchString(filepath.ToSlash(at)) {
			versions[name] = version
		}
	})
	return versions
}

func walkPackages(t *testing.T, dir string, each func(name, version, at string)) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
		if err != nil || !strings.Contains(path, "node_modules") {
			return nil //nolint:nilerr // a link to nowhere holds no package
		}
		var m struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		}
		if raw, err := os.ReadFile(filepath.Join(path, "package.json")); err == nil && json.Unmarshal(raw, &m) == nil {
			each(m.Name, m.Version, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// npmRegistry serves the packages it was given.
type npmRegistry struct {
	tarballs map[string][]byte
	docs     map[string][]byte
	url      string
}

func (n *npmRegistry) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, ok := n.tarballs[r.URL.Path]
	if !ok {
		w.Header().Set("Content-Type", "application/json")
		body, ok = n.docs[strings.TrimPrefix(r.URL.Path, "/")]
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Write(body) //nolint:errcheck // the client that went away is a package manager that fails by itself
}

// fakeRegistry serves verdict, the package that holds its binary, and one
// package more, the first two in versions 1.0.0 and 2.0.0.
func fakeRegistry(t *testing.T) string {
	t.Helper()
	n := &npmRegistry{tarballs: map[string][]byte{}, docs: map[string][]byte{}}
	server := httptest.NewServer(n)
	t.Cleanup(server.Close)
	n.url = server.URL
	n.add(t, verdictPackage, "1.0.0", "2.0.0")
	n.add(t, platformPackage, "1.0.0", "2.0.0")
	n.add(t, bystander, "1.0.0")
	return server.URL + "/"
}

func (n *npmRegistry) add(t *testing.T, name string, versions ...string) {
	t.Helper()
	all, latest := map[string]any{}, ""
	for _, version := range versions {
		all[version], latest = n.release(t, name, version), version
	}
	n.docs[name] = marshaled(t, map[string]any{"name": name, "dist-tags": map[string]string{"latest": latest}, "versions": all})
}

func (n *npmRegistry) release(t *testing.T, name, version string) map[string]any {
	t.Helper()
	m := map[string]any{"name": name, "version": version}
	if name == verdictPackage {
		m["dependencies"] = map[string]string{platformPackage: version}
		m["bin"] = map[string]string{"verdict": "bin/verdict"}
	}
	path := "/tarballs/" + strings.ReplaceAll(name, "/", "_") + "-" + version + ".tgz"
	n.tarballs[path] = packed(t, m)
	sum := sha512.Sum512(n.tarballs[path])
	m["dist"] = map[string]string{"tarball": n.url + path, "integrity": "sha512-" + base64.StdEncoding.EncodeToString(sum[:])}
	return m
}

func marshaled(t *testing.T, doc any) []byte {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func packed(t *testing.T, manifest map[string]any) []byte {
	t.Helper()
	var out bytes.Buffer
	zipped := gzip.NewWriter(&out)
	archive := tar.NewWriter(zipped)
	err := errors.Join(
		tarred(archive, "package/package.json", marshaled(t, manifest)),
		tarred(archive, "package/bin/verdict", []byte("#!/bin/sh\n")),
		archive.Close(), zipped.Close(),
	)
	if err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func tarred(archive *tar.Writer, name string, body []byte) error {
	header := archive.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body))})
	_, err := archive.Write(body)
	return errors.Join(header, err)
}
