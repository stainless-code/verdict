package run

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

// ownBox reports a launch whose agent has to start a sandbox of its own in the
// read-only copy.
func (st *state) ownBox() bool {
	return !st.req.AllowShell && !st.box.sandboxed() && runtime.GOOS == goosLinux
}

// shut makes the review copy read-only, with what the agent's own sandbox
// mounts over in it.
func (st *state) shut(args *launchArgs, v *view) error {
	if st.ownBox() {
		if err := v.makeMounts(args.def.OwnBox.Mounts); err != nil {
			return err
		}
	}
	return v.shutUnless(st.req.AllowShell)
}

func (v *view) makeMounts(names []string) error {
	for _, name := range names {
		if err := storepath.Mkdir(filepath.Join(v.cwd, name), viewDirMode); err != nil && !errors.Is(err, fs.ErrExist) {
			return jq.Sealed("prepare the review copy for the agent's own sandbox", err)
		}
	}
	return nil
}

// checkOwnBox starts the agent's own sandbox in the copy, without a model: one
// that cannot start there fails every command of the review. One that fails in
// a folder it may write as well is none of the copy's doing.
func (st *state) checkOwnBox(ctx context.Context, args *launchArgs, v *view, env []string) error {
	if !st.ownBox() || st.box == nil || st.box.posture != postureSelfSandboxed ||
		len(args.def.OwnBox.Check) == 0 || !core.StartsHostProcesses(st.commander()) {
		return nil
	}
	inCopy := st.ownBoxFails(ctx, args, v.cwd, env)
	if inCopy == "" {
		return nil
	}
	if anywhere := st.ownBoxFails(ctx, args, v.tmp, env); anywhere != "" {
		st.warn(core.Msgf("could not check that the sandbox of %s starts (%s)", args.def.Name, st.redact(args, anywhere)))
		return nil
	}
	return &core.StartError{Err: &policyError{err: jq.NewErrf(
		"%s's own sandbox does not start in the read-only review copy (%s); leave out %s to review in verdict's sandbox, "+
			"or pass %s, which leaves the copy writable", args.def.Name, inCopy, flagAllowUnsandboxed, flagAllowShell)}}
}

func (st *state) ownBoxFails(ctx context.Context, args *launchArgs, dir string, env []string) string {
	ctx, cancel := context.WithTimeout(ctx, hostsandbox.ProbeTime)
	defer cancel()
	res, err := st.commander().Run(ctx, &core.Command{
		Argv: slices.Concat([]string{args.bin}, args.def.OwnBox.Check), Env: env, Dir: dir,
		Stdin: strings.NewReader(""), OutputCap: reviewProbeCap,
	})
	ownExit(&res)
	switch {
	case ctx.Err() != nil || res.TimedOut:
		return "no answer within " + hostsandbox.ProbeTime.String()
	case err != nil:
		return err.Error()
	case res.ExitCode == 0:
		return ""
	}
	said, _, _ := strings.Cut(strings.TrimSpace(res.Stderr+res.Stdout), "\n")
	return core.FoldLine(said)
}
