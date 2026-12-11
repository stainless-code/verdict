package fixcore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/repro"
)

const (
	codeNoReproduction = "no-reproduction"
	codeHeadMismatch   = "head-mismatch"
	codeTestConflict   = "test-conflict"

	promotedDir     = ".verdict/tests"
	worktreeState   = ".verdict"
	keyRigor        = "rigor"
	promotedDirPerm = 0o755
	promotedFileMs  = 0o644
)

func (st *state) runPromotion(
	ctx context.Context,
	dir, ledgerPath string,
	store *ledgerDoc,
	entries []any,
	fixOpen, fixOpenInline int,
) *core.RefusalError {
	full, rec, ref := st.resolveTest(entries)
	if ref != nil {
		return ref
	}
	receiptPath, receiptCmd, ref := st.testReceipt(rec, full)
	if ref != nil {
		return ref
	}
	artifact, err := repro.Read(dir, full, receiptPath)
	if err != nil {
		return st.refuse(codeNoReproduction, fmt.Sprintf(
			"fix --test: sig %s has no retained artifact: %s",
			readcommon.Prefix(full), err.Error()))
	}
	destRel := promotedDir + "/" + filepath.Base(receiptPath)
	if ref := st.writePromoted(destRel, artifact); ref != nil {
		return ref
	}
	promotedCmd := promotedCommand(receiptCmd, receiptPath, destRel)
	committed := false
	if st.req.Commit {
		var ref *core.RefusalError
		committed, ref = st.commitPromoted(ctx, destRel, full)
		if ref != nil {
			return ref
		}
	}
	st.humanf("» test: %s (%d bytes)\n", destRel, len(artifact))
	st.humanf("run: %s\n", promotedCmd)
	st.next = fmt.Sprintf("promoted regression test at %s — run %s", destRel, promotedCmd)
	st.data = &Data{
		Dir:        dir,
		Ledger:     ledgerPath,
		Sig:        &full,
		MaxPasses:  maxPasses,
		OpenInline: fixOpenInline,
		Fixed:      fixedCount(entries),
		Open:       fixOpen,
		Stopped:    stoppedCount(store),
		Complete:   false,
		TestPath:   &destRel,
		Committed:  committed,
	}
	return nil
}

func (st *state) resolveTest(entries []any) (string, *jq.Obj, *core.RefusalError) {
	flag := st.req.Test
	full := readcommon.ResolveSig(entries, flag)
	switch full {
	case resolveNone:
		return "", nil, st.refuse(codeBadSig, fmt.Sprintf(
			"fix --test: sig prefix '%s' not in store "+
				"(list open inline sigs with report --status open --kind inline)",
			readcommon.PrefixN(flag, sigPrefixMsgLen)))
	case resolveMany:
		return "", nil, st.refuse("ambiguous-sig", fmt.Sprintf(
			"fix --test: sig prefix '%s' is ambiguous "+
				"(copy the full prefix from report output)",
			readcommon.PrefixN(flag, sigPrefixMsgLen)))
	}
	rec := findEntry(entries, full)
	if kindOf(rec) != kindInline {
		return "", nil, st.refuse(codeBadSig, fmt.Sprintf(
			"fix --test: sig %s is a %s finding (--test picks inline only)",
			readcommon.Prefix(full), kindOf(rec)))
	}
	if statusOf(rec) != statusOpen {
		return "", nil, st.refuse(codeBadSig, fmt.Sprintf(
			"fix --test: sig %s is %s (--test promotes open sigs only)",
			readcommon.Prefix(full), statusOf(rec)))
	}
	if rigor := interpOf(rec, keyRigor); rigor != "reproduced" {
		return "", nil, st.refuse(codeBadSig, fmt.Sprintf(
			"fix --test: sig %s is %s (--test promotes reproduced findings only)",
			readcommon.Prefix(full), rigor))
	}
	return full, rec, nil
}

func (st *state) testReceipt(rec *jq.Obj, full string) (string, string, *core.RefusalError) {
	raw, _ := rec.Get("reproduction")
	obj, ok := raw.(*jq.Obj)
	if !ok || obj == nil {
		return "", "", st.refuse(codeNoReproduction, fmt.Sprintf(
			"fix --test: sig %s carries no reproduction receipt "+
				"(re-run %s with a reproduction block)",
			readcommon.Prefix(full), st.landVerb()))
	}
	pathRaw, _ := obj.Get("path")
	cmdRaw, _ := obj.Get("command")
	pathStr, okP := pathRaw.(string)
	cmdStr, okC := cmdRaw.(string)
	if !okP || !okC || pathStr == "" || cmdStr == "" {
		return "", "", st.refuse(codeNoReproduction, fmt.Sprintf(
			"fix --test: sig %s carries an unreadable reproduction receipt",
			readcommon.Prefix(full)))
	}
	return pathStr, cmdStr, nil
}

func (st *state) existingPromotedRefusal(root *os.Root, info os.FileInfo, destRel string, artifact []byte) *core.RefusalError {
	if !info.Mode().IsRegular() {
		return st.refuse(codeTestConflict, fmt.Sprintf(
			"fix --test: target %s is not a regular file — refusing to overwrite it", destRel))
	}
	existing, err := root.ReadFile(destRel)
	if err != nil {
		return st.refuse(codeFixFailed, fmt.Sprintf(
			"fix --test: could not read existing %s: %v", destRel, err))
	}
	if bytes.Equal(existing, artifact) {
		return nil
	}
	return st.refuse(codeTestConflict, fmt.Sprintf(
		"fix --test: target %s already exists with different bytes — refusing to overwrite it",
		destRel))
}

func (st *state) writePromoted(destRel string, artifact []byte) *core.RefusalError {
	root, ref := st.promotedRoot()
	if ref != nil {
		return ref
	}
	defer func() { _ = root.Close() }()
	if info, err := root.Lstat(destRel); err == nil {
		return st.existingPromotedRefusal(root, info, destRel, artifact)
	} else if !errors.Is(err, os.ErrNotExist) {
		return st.refuse(codeFixFailed, fmt.Sprintf(
			"fix --test: could not stat %s: %v", destRel, err))
	}
	if err := root.MkdirAll(promotedDir, promotedDirPerm); err != nil {
		return st.refuse(codeFixFailed, fmt.Sprintf(
			"fix --test: could not create %s: %v", promotedDir, err))
	}
	return st.installPromoted(root, destRel, artifact)
}

func (st *state) installPromoted(root *os.Root, destRel string, artifact []byte) *core.RefusalError {
	f, err := root.OpenFile(destRel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, promotedFileMs)
	switch {
	case errors.Is(err, os.ErrExist):
		return st.existingPromoted(root, destRel, artifact)
	case err != nil:
		return st.refuse(codeFixFailed, fmt.Sprintf(
			"fix --test: could not write %s: %v", destRel, err))
	}
	if _, err := f.Write(artifact); err != nil {
		_ = f.Close()
		return st.abandonPromoted(root, destRel, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return st.abandonPromoted(root, destRel, err)
	}
	if err := f.Close(); err != nil {
		return st.abandonPromoted(root, destRel, err)
	}
	return nil
}

func (st *state) existingPromoted(root *os.Root, destRel string, artifact []byte) *core.RefusalError {
	info, err := root.Lstat(destRel)
	if err != nil {
		return st.refuse(codeFixFailed, fmt.Sprintf(
			"fix --test: could not stat %s: %v", destRel, err))
	}
	return st.existingPromotedRefusal(root, info, destRel, artifact)
}

func (st *state) abandonPromoted(root *os.Root, destRel string, err error) *core.RefusalError {
	_ = root.Remove(destRel) //nolint:errcheck // the partial bytes are dead; the refusal carries the failure
	return st.refuse(codeFixFailed, fmt.Sprintf(
		"fix --test: could not write %s: %v", destRel, err))
}

func (st *state) promotedRoot() (*os.Root, *core.RefusalError) {
	root, err := os.OpenRoot(st.req.RepoRootPath())
	if err != nil {
		return nil, st.refuse(codeFixFailed, fmt.Sprintf(
			"fix --test: could not open the worktree root: %v", err))
	}
	for _, rel := range []string{worktreeState, promotedDir} {
		if ref := st.checkPromotedComponent(root, rel); ref != nil {
			_ = root.Close()
			return nil, ref
		}
	}
	return root, nil
}

func (st *state) checkPromotedComponent(root *os.Root, rel string) *core.RefusalError {
	info, err := root.Lstat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return st.refuse(codeFixFailed, fmt.Sprintf(
			"fix --test: could not inspect %s: %v", rel, err))
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return st.refuse(codeTestConflict, fmt.Sprintf(
			"fix --test: %s is a symlink — refusing to write outside the worktree", rel))
	}
	if !info.IsDir() {
		return st.refuse(codeTestConflict, fmt.Sprintf(
			"fix --test: %s is not a directory — refusing to promote into it", rel))
	}
	return nil
}

func promotedCommand(receiptCmd, receiptPath, destRel string) string {
	ref := "tests/" + filepath.Base(receiptPath)
	return rewriteBundleRef(rewriteBundleRef(receiptCmd, "./"+ref, destRel), ref, destRel)
}

func rewriteBundleRef(cmd, from, to string) string {
	var sb strings.Builder
	for idx := 0; idx < len(cmd); {
		i := strings.Index(cmd[idx:], from)
		if i < 0 {
			sb.WriteString(cmd[idx:])
			break
		}
		start := idx + i
		end := start + len(from)
		if !refBoundary(cmd, start) || !refEndBoundary(cmd, end) {
			sb.WriteString(cmd[idx:end])
			idx = end
			continue
		}
		sb.WriteString(cmd[idx:start])
		sb.WriteString(to)
		idx = end
	}
	return sb.String()
}

func pathByte(b byte) bool {
	switch {
	case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9':
		return true
	case b == '/', b == '.', b == '-', b == '_', b == '+':
		return true
	default:
		return false
	}
}

func refBoundary(cmd string, start int) bool {
	if start == 0 {
		return true
	}
	return !pathByte(cmd[start-1])
}

func refEndBoundary(cmd string, end int) bool {
	if end >= len(cmd) {
		return true
	}
	return !pathByte(cmd[end])
}

func (st *state) commitPromoted(ctx context.Context, destRel, full string) (bool, *core.RefusalError) {
	if _, err := st.runGit(ctx, "add", "--", destRel); err != nil {
		return false, st.refuse(codeFixFailed, fmt.Sprintf(
			"fix --test: could not stage %s: %v", destRel, err))
	}
	cached, err := st.runGit(ctx, "diff", "--cached", "--name-only", "--", destRel)
	if err != nil {
		return false, st.refuse(codeFixFailed, fmt.Sprintf(
			"fix --test: could not inspect staged %s: %v", destRel, err))
	}
	if strings.TrimSpace(cached.Stdout) == "" {
		return true, nil
	}
	msg := "test: regression for " + full
	if _, err := st.runGit(ctx, "commit", "-m", msg, "--", destRel); err != nil {
		return false, st.refuse(codeFixFailed, fmt.Sprintf(
			"fix --test: could not commit %s: %v", destRel, err))
	}
	return true, nil
}
