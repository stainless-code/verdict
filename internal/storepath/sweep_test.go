package storepath_test

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/storelock"
	"github.com/stainless-code/verdict/internal/storepath"
	"github.com/stainless-code/verdict/internal/testkit/linksweep"
)

const inBundle = ".verdict/state/42"

func at(root, name string) string { return filepath.Join(root, filepath.FromSlash(inBundle), name) }

func text(err error) string {
	if err != nil {
		return err.Error()
	}
	return ""
}

// unlocked releases a lock the sweep took on a real layout.
func unlocked(release func(), err error) string {
	if err == nil {
		release()
	}
	return text(err)
}

// inRoot runs write through a root opened on the repository, as the services
// that confine a write to it do.
func inRoot(root string, write func(*os.Root, string) error) string {
	confined, err := os.OpenRoot(root)
	if err != nil {
		return err.Error()
	}
	return text(errors.Join(write(confined, filepath.FromSlash(inBundle+"/file")), confined.Close()))
}

func seedFile(root string) error {
	if err := os.MkdirAll(at(root, "sub"), 0o755); err != nil {
		return err
	}
	return os.WriteFile(at(root, "sub/file"), []byte("kept"), 0o600)
}

var data = []byte("bytes")

type write = func(ctx context.Context, root string) string

// atomicWrites are the rows for every way internal/atomic writes a file.
func atomicWrites() map[string]write {
	return map[string]write{
		"internal/atomic.WriteFile": func(_ context.Context, root string) string {
			return text(atomic.WriteFile(at(root, "file"), data))
		},
		"internal/atomic.WriteFileMode": func(_ context.Context, root string) string {
			return text(atomic.WriteFileMode(at(root, "file"), data, 0o600))
		},
		"internal/atomic.WriteErrSidecar": func(_ context.Context, root string) string {
			return text(atomic.WriteErrSidecar(at(root, "file"), data))
		},
		"internal/atomic.WriteFileKeepingModTime": func(_ context.Context, root string) string {
			return text(atomic.WriteFileKeepingModTime(at(root, "file"), data))
		},
		"internal/atomic.WriteFileIn": func(_ context.Context, root string) string {
			return inRoot(root, func(r *os.Root, name string) error { return atomic.WriteFileIn(r, name, data) })
		},
		"internal/atomic.WriteFileModeIn": func(_ context.Context, root string) string {
			return inRoot(root, func(r *os.Root, name string) error {
				return atomic.WriteFileModeIn(r, name, data, 0o600)
			})
		},
		"internal/atomic.WriteFileModeInAt": func(_ context.Context, root string) string {
			return inRoot(root, func(r *os.Root, name string) error {
				return atomic.WriteFileModeInAt(r, name, data, 0o600, time.Unix(0, 0))
			})
		},
		"internal/atomic.CreateFileModeIn": func(_ context.Context, root string) string {
			return inRoot(root, func(r *os.Root, name string) error {
				_, err := atomic.CreateFileModeIn(r, name, data, 0o600)
				return err
			})
		},
	}
}

// seedLeafLink makes the file a link to its neighbor, which WriteThrough
// follows by design: only a look at the way to the link can then stop a write
// through a linked bundle.
func seedLeafLink(root string) error {
	if err := os.WriteFile(at(root, "real"), []byte("kept"), 0o600); err != nil {
		return err
	}
	err := os.Symlink("real", at(root, "file"))
	if runtime.GOOS == "windows" {
		return nil // an unprivileged host makes no link; the plain row still runs
	}
	return err
}

// TestWriteThroughRefusesALinkedStoreDirectory sweeps the operator-named
// write, which follows a link at the file itself and never one above it.
func TestWriteThroughRefusesALinkedStoreDirectory(t *testing.T) {
	linksweep.Run(t, "internal/atomic.WriteThrough", linksweep.Writer{
		Seed: seedLeafLink,
		Write: func(_ context.Context, root string) string {
			return text(atomic.WriteThrough(at(root, "file"), data, 0o600))
		},
	})
}

// lockAndDirWrites are the rows for the locks and for what creates or opens a
// directory.
func lockAndDirWrites() map[string]write {
	return map[string]write{
		"internal/storelock.Acquire": func(_ context.Context, root string) string {
			return unlocked(storelock.Acquire(at(root, "store"), storelock.DefaultWait))
		},
		"internal/storelock.AcquireContext": func(ctx context.Context, root string) string {
			return unlocked(storelock.AcquireContext(ctx, at(root, "store"), storelock.DefaultWait))
		},
		"internal/storepath.Mkdir": func(_ context.Context, root string) string {
			return text(storepath.Mkdir(at(root, "new"), 0o755))
		},
		"internal/storepath.MkdirAll": func(_ context.Context, root string) string {
			return text(storepath.MkdirAll(at(root, "new/deeper"), 0o755))
		},
		"internal/storepath.MkdirTemp": func(_ context.Context, root string) string {
			_, err := storepath.MkdirTemp(at(root, ""), "tmp-*")
			return text(err)
		},
		"internal/storepath.OpenRoot": func(_ context.Context, root string) string {
			opened, err := storepath.OpenRoot(at(root, ""))
			if err != nil {
				return err.Error()
			}
			return text(opened.Close())
		},
	}
}

// TestStorePrimitivesRefuseALinkedStoreDirectory sweeps the calls every other
// store write goes through.
func TestStorePrimitivesRefuseALinkedStoreDirectory(t *testing.T) {
	rows := atomicWrites()
	maps.Copy(rows, lockAndDirWrites())
	for id, run := range rows {
		linksweep.Run(t, id, linksweep.Writer{Write: run})
	}
}

// TestStoreRemovalsRefuseALinkedStoreDirectory sweeps the two removals, which
// need something there to remove.
func TestStoreRemovalsRefuseALinkedStoreDirectory(t *testing.T) {
	removals := map[string]write{
		"internal/storepath.Remove": func(_ context.Context, root string) string {
			return text(storepath.Remove(at(root, "sub/file")))
		},
		"internal/storepath.RemoveAll": func(_ context.Context, root string) string {
			return text(storepath.RemoveAll(at(root, "sub")))
		},
	}
	for id, remove := range removals {
		linksweep.Run(t, id, linksweep.Writer{Seed: seedFile, Write: remove})
	}
}
