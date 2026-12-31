package upgrade_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/upgrade"
	"github.com/stainless-code/verdict/internal/shellquote"
)

// TestNoCommandForAFolderNobodyNames holds verdict to what a manifest or a
// known layout says. Elsewhere npm would remove what it finds.
func TestNoCommandForAFolderNobodyNames(t *testing.T) {
	const platform = "node_modules/@stainless-code/verdict-any/bin"
	for name, tc := range map[string]struct {
		files map[string]string
		at    string
		in    string
		want  string
	}{
		"no manifest": {at: "lib2/" + platform},
		"a manifest that does not name it": {
			at: "app/" + platform, files: map[string]string{"app/package.json": `{"dependencies":{"left-pad":"1"}}`},
		},
		"a manifest that cannot be read": {at: "app/" + platform, files: map[string]string{"app/package.json": `{"dependencies":`}},
		"brought along by another global tool": {
			at:    "v26/lib/node_modules/tool/" + platform,
			files: map[string]string{"v26/lib/node_modules/tool/package.json": `{"dependencies":{"@stainless-code/verdict":"1"}}`},
		},
		"volta": {
			at: ".volta/tools/image/packages/@stainless-code/verdict/lib/" + platform, want: "volta uninstall @stainless-code/verdict",
		},
		"pnpm's shared store, for a project": {at: "share/pnpm/store/v11/links/@stainless-code/verdict-any/1.0.0/abc/" + platform},
		"a project folder called lib": {
			at: "app/lib/" + platform, in: "app/lib", want: "npm uninstall @stainless-code/verdict",
			files: map[string]string{
				"app/lib/package.json": `{"dependencies":{"@stainless-code/verdict":"1"}}`, "app/bin/verdict": "a script of the project",
			},
		},
		"a yarn global folder elsewhere": {
			at: "data/yarn/global/" + platform, want: "yarn global remove @stainless-code/verdict",
			files: map[string]string{"data/yarn/global/package.json": `{"dependencies":{"@stainless-code/verdict":"1"}}`},
		},
		"a yarn project": {
			at: "app/" + platform, in: "app", want: "yarn remove @stainless-code/verdict",
			files: map[string]string{"app/package.json": `{"devDependencies":{"@stainless-code/verdict":"1"}}`, "app/yarn.lock": ""},
		},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			upgraded, removed := refusedBelow(t, home, "", tc.files, tc.at)
			assertSays(t, removed, removedIn(home, tc.in, tc.want))
			if tc.want == "" {
				assertNoCommand(t, refusalText(upgraded))
				assertNoCommand(t, refusalText(removed))
			}
		})
	}
}

// removedIn is how uninstall names a command for a folder of home on this
// system, "" for one that needs no folder.
func removedIn(home, folder, command string) string {
	if folder == "" {
		return command
	}
	folder = filepath.Join(home, filepath.FromSlash(folder))
	if runtime.GOOS == "windows" {
		return "in the folder " + folder + ", remove it with: " + command
	}
	return "remove it with: cd " + shellquote.Arg(folder) + " && " + command
}

// TestWindowsGetsNoLineItsShellsCannotRun holds what is printed there to what
// cmd.exe and PowerShell 5 both take: double quotes, no && and no cd.
func TestWindowsGetsNoLineItsShellsCannotRun(t *testing.T) {
	const (
		below    = "/node_modules/@stainless-code/verdict-any/bin"
		manifest = `{"dependencies":{"@stainless-code/verdict":"1"}}`
	)
	for folder, tc := range map[string]struct {
		file, body, upgrade, remove string
	}{
		"my app": {
			file: "package.json", body: manifest,
			upgrade: "; in the folder %s, run: npm install @stainless-code/verdict@latest",
			remove:  "; in the folder %s, remove it with: npm uninstall @stainless-code/verdict",
		},
		"my node": {
			file: "verdict.cmd", upgrade: `; run: npm install -g --prefix "%s" @stainless-code/verdict@latest`,
			remove: `; remove it with: npm uninstall -g --prefix "%s" @stainless-code/verdict`,
		},
		"100% node": {
			file: "verdict.cmd", upgrade: ": update it with the npm that has its global packages in %s",
			remove: "; remove it with the npm that has its global packages in %s",
		},
	} {
		t.Run(folder, func(t *testing.T) {
			home := t.TempDir()
			upgraded, removed := refusedBelow(t, home, "windows", map[string]string{folder + "/" + tc.file: tc.body}, folder+below)
			at := filepath.Join(home, folder)
			assertSays(t, upgraded, strings.Replace(tc.upgrade, "%s", at, 1))
			assertSays(t, removed, strings.Replace(tc.remove, "%s", at, 1))
		})
	}
}

// refusedBelow is what upgrade and uninstall say on goos, "" for this system,
// of a binary at bin.
func refusedBelow(t *testing.T, home, goos string, files map[string]string, at string) (upgraded, removed *core.RefusalError) {
	t.Helper()
	for file, body := range files {
		writeAt(t, filepath.Join(home, filepath.FromSlash(file)), body)
	}
	bin := filepath.Join(home, filepath.FromSlash(at))
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	req := baseRequest(t)
	req.GOOS = goos
	req.Env["HOME"], req.Executable = home, writeBinary(t, bin, "verdict", "x")
	_, upgraded = upgrade.Run(t.Context(), &req)
	_, removed = upgrade.Uninstall(t.Context(), &req)
	return upgraded, removed
}

func assertNoCommand(t *testing.T, said string) {
	t.Helper()
	if strings.Contains(said, "npm ") || strings.Contains(said, " && ") || !strings.Contains(said, "whatever put it there") {
		t.Errorf("it names a command, or not who to ask:\n%s", said)
	}
}

func refusalText(ref *core.RefusalError) string {
	if ref == nil {
		return ""
	}
	return ref.Message
}

func writeAt(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}
