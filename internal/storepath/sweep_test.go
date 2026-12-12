package storepath_test

import (
	"context"
	"errors"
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

func unlocked(release func(), err error) string {
	if err == nil {
		release()
	}
	return text(err)
}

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

func TestAtomicWritesRefuseALinkedStoreDirectory(t *testing.T) {
	linksweep.RunAll(t, nil, map[string]write{
		"internal/atomic.Replace": func(_ context.Context, root string) string {
			from := filepath.Join(root, "staged")
			if err := os.WriteFile(from, data, 0o600); err != nil {
				return err.Error()
			}
			return text(atomic.Replace(from, at(root, "file")))
		},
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
	})
}

func seedLeafLink(root string) error {
	if err := os.WriteFile(at(root, "real"), []byte("kept"), 0o600); err != nil {
		return err
	}
	err := os.Symlink("real", at(root, "file"))
	if runtime.GOOS == "windows" {
		return nil
	}
	return err
}

func TestWriteThroughRefusesALinkedStoreDirectory(t *testing.T) {
	linksweep.Run(t, "internal/atomic.WriteThrough", linksweep.Writer{
		Seed: seedLeafLink,
		Write: func(_ context.Context, root string) string {
			return text(atomic.WriteThrough(at(root, "file"), data, 0o600))
		},
	})
}

func TestStorePrimitivesRefuseALinkedStoreDirectory(t *testing.T) {
	linksweep.RunAll(t, nil, map[string]write{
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
	})
}

func TestStoreRemovalsRefuseALinkedStoreDirectory(t *testing.T) {
	linksweep.RunAll(t, seedFile, map[string]write{
		"internal/storepath.Remove": func(_ context.Context, root string) string {
			return text(storepath.Remove(at(root, "sub/file")))
		},
		"internal/storepath.RemoveAll": func(_ context.Context, root string) string {
			return text(storepath.RemoveAll(at(root, "sub")))
		},
	})
}
