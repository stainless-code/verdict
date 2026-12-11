package fetchcore

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

const unmarkedConfig = `{"defaults":{"chunk":false}}`

const unmarkedConfigRefusal = `.verdict/config.json: schema_version: missing format marker, want the string "1"`

func TestRunLocalBadConfigRefusalNamesFileAndLeavesNoBundle(t *testing.T) {
	t.Chdir(t.TempDir())
	_, _, err := runLocalStagedDiff(t, capTestDiff, nil,
		map[string]string{".verdict/config.json": unmarkedConfig}, false)
	if ref := requireRefusal(t, err, "bad-config"); ref.Message != unmarkedConfigRefusal {
		t.Errorf("message = %q, want %q", ref.Message, unmarkedConfigRefusal)
	}
	if _, err := os.Lstat(".verdict/state/local-mine"); !os.IsNotExist(err) {
		t.Errorf("refused run left .verdict/state/local-mine behind (stat err %v)", err)
	}
}

func TestRunLocalBadConfigRefusalKeepsExistingBundle(t *testing.T) {
	t.Chdir(t.TempDir())
	const prior = ".verdict/state/local-mine/findings.json"
	if err := os.MkdirAll(".verdict/state/local-mine", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prior, []byte("[]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := runLocalStagedDiff(t, capTestDiff, nil,
		map[string]string{".verdict/config.json": unmarkedConfig}, false)
	if ref := requireRefusal(t, err, "bad-config"); ref.Message != unmarkedConfigRefusal {
		t.Errorf("message = %q, want %q", ref.Message, unmarkedConfigRefusal)
	}
	raw, rerr := os.ReadFile(prior)
	if rerr != nil || string(raw) != "[]\n" {
		t.Errorf("refused re-fetch touched the prior bundle: %q, %v", raw, rerr)
	}
	if _, serr := os.Stat(".verdict/state/local-mine/controls.json"); serr != nil {
		t.Errorf("the refused re-fetch's own controls.json is gone: %v", serr)
	}
}

func TestRunGitHubBadConfigRefusalLeavesNoBundle(t *testing.T) {
	t.Chdir(t.TempDir())
	cmdr := fetchHappyCommander(t)
	scriptBasePolicy(cmdr, fetchTestBase, unmarkedConfig)
	var human, diag bytes.Buffer
	var streamed []string
	_, err := Run(context.Background(), fetchTestReq(cmdr, &human, &diag, &streamed))
	if ref := requireRefusal(t, err, "bad-config"); ref.Message != unmarkedConfigRefusal {
		t.Errorf("message = %q, want %q", ref.Message, unmarkedConfigRefusal)
	}
	if _, err := os.Lstat(".verdict/state/7"); !os.IsNotExist(err) {
		t.Errorf("refused fetch left .verdict/state/7 behind (stat err %v)", err)
	}
}

type hookCommander struct {
	*scriptCommander
	hook  func()
	match string
	fired bool
}

func (h *hookCommander) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if !h.fired && slices.Contains(cmd.Argv, h.match) {
		h.fired = true
		h.hook()
	}
	return h.scriptCommander.Run(ctx, cmd)
}

func runLocalHooked(t *testing.T, match string, hook func()) error {
	t.Helper()
	cmdr := stagedLocalCommander(t, capTestDiff)
	scriptBasePolicy(cmdr, localTestHead, unmarkedConfig)
	var human, diag bytes.Buffer
	var streamed []string
	req := localScriptReq(cmdr, &human, &diag, &streamed, nil, LocalFlags{Staged: true})
	req.Commander = &hookCommander{scriptCommander: cmdr, match: match, hook: hook}
	_, err := RunLocal(context.Background(), req)
	return err
}

func TestRunLocalRefusalKeepsABundleAnotherRunCreated(t *testing.T) {
	t.Chdir(t.TempDir())
	const theirs = ".verdict/state/local-mine/source.json"
	err := runLocalHooked(t, "--is-inside-work-tree", func() {
		if err := os.MkdirAll(".verdict/state/local-mine", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(theirs, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	if ref := requireRefusal(t, err, "bad-config"); ref.Message != unmarkedConfigRefusal {
		t.Errorf("message = %q, want %q", ref.Message, unmarkedConfigRefusal)
	}
	if raw, rerr := os.ReadFile(theirs); rerr != nil || string(raw) != "{}\n" {
		t.Errorf("refused run removed the other run's bundle: %q, %v", raw, rerr)
	}
}

func TestRunLocalRefusalWarnsWhenTheBundleCannotBeRemoved(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	target := filepath.Join(root, "elsewhere")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	err := runLocalHooked(t, "diff", func() {
		if err := os.RemoveAll(".verdict/state/local-mine"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, ".verdict/state/local-mine"); err != nil {
			t.Skipf("this platform cannot create symlinks here: %v", err)
		}
	})
	ref := requireRefusal(t, err, "fetch-failed")
	requireNothingIn(t, target)
	want := "could not remove the refused run's bundle .verdict/state/local-mine: " +
		filepath.Join(".verdict", "state", "local-mine") + " is a symlink: refusing to remove through it"
	if !slices.Contains(ref.Warnings, want) {
		t.Errorf("warnings = %q, want %q", ref.Warnings, want)
	}
	if _, lerr := os.Lstat(".verdict/state/local-mine"); lerr != nil {
		t.Errorf("the link was removed: %v", lerr)
	}
}

func requireNothingIn(t *testing.T, dir string) {
	t.Helper()
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("link target gained files: %v, %v", entries, err)
	}
}

func TestRunGitHubRefusalAfterCreateLeavesNoBundle(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	if err := os.MkdirAll(".verdict/state", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ignore-target"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "ignore-target"), ".verdict/state/.gitignore"); err != nil {
		t.Skipf("this platform cannot create symlinks here: %v", err)
	}
	cmdr := fetchHappyCommander(t)
	var human, diag bytes.Buffer
	var streamed []string
	_, err := Run(context.Background(), fetchTestReq(cmdr, &human, &diag, &streamed))
	if _, ok := errors.AsType[*core.RefusalError](err); !ok {
		t.Fatalf("err = %v, want a typed refusal", err)
	}
	if _, err := os.Lstat(".verdict/state/7"); !os.IsNotExist(err) {
		t.Errorf("refused fetch left .verdict/state/7 behind (stat err %v)", err)
	}
}
