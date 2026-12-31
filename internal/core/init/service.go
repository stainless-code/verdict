// Package initcore is the init verb's domain service: the guided offline
// scaffolder that writes the typed `.verdict/config.json` with style
// presets beside the `.verdict/kb.jsonl` starter and the tracked-shape
// `.verdict/.gitignore`, then runs check-tree validation. With `--ci` it also
// writes the every-PR workflow. A file that exists only gains what it lacks;
// replacing one takes --force. Machine mode never prompts.
package initcore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/kb"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/storepath"
)

const (
	codeInitFailed   = "init-failed"
	codeBadSettings  = "bad-settings"
	codeBadConfig    = "bad-config"
	codeBadBudget    = "bad-budget"
	codeBadPreset    = "bad-preset"
	codeUnknownAgent = "unknown-agent"
	// CodeNeedsConfirm is the refusal for a change to existing files that
	// nobody confirmed.
	CodeNeedsConfirm   = "needs-confirm"
	reviewDotName      = ".verdict"
	newlineStr         = "\n"
	humanRaw           = "%s"
	scaffoldDirPerm    = 0o777
	flagCommentTrigger = "--comment-trigger"
	flagPrint          = "--print"
	flagAgent          = "--agent"
	flagKeySecret      = "--key-secret"
	statusCreate       = "create"
	statusKeep         = "keep"
	statusOverwrite    = "overwrite"
	statusPresent      = "present"
	ciGitHub           = "github"
)

// Request carries the resolved init invocation.
type Request struct { //nolint:govet // the transport contract keeps its field order
	core.ReadRequest
	Preset    string `enum:"chill|standard|strict"`
	CI        string `enum:"github|forgejo|gitlab"`
	Agent     string
	KeySecret string
	// Yes answers the question, Force replaces: the CI file on a --ci run, the
	// .verdict files otherwise.
	Yes         bool
	Force       bool
	Interactive bool
	Print       bool
	// CommentTrigger adds the opt-in `/verdict` comment re-run to a GitHub
	// workflow.
	CommentTrigger bool
	// Machine is the --json mode.
	Machine    bool
	Human      io.Writer
	Diag       io.Writer
	ReadAnswer func() string
}

// Response carries the completed scaffold.
type Response struct {
	At       string
	Next     string
	Data     *Data
	Warnings []string
	ExitCode int
}

// Data is the init envelope's data profile. The CI fields are present only
// on a --ci run.
type Data struct {
	Preset         string
	KBMinJudged    jq.Number
	KBMaxFPRate    jq.Number
	CI             string
	WorkflowPath   string
	WorkflowStatus string
	Workflow       string
	RootPath       string
	RootStatus     string
	RootWorkflow   string
	IncludeSnippet string
	Files          []string
	CheckTreeClean bool
}

// Wire renders the profile in published wire order.
func (d *Data) Wire() *jq.Obj {
	out := jq.NewObj(
		"preset", d.Preset,
		"kb_min_judged", d.KBMinJudged,
		"kb_max_fp_rate", d.KBMaxFPRate,
		"files", fileValues(d.Files),
		"check_tree_clean", d.CheckTreeClean,
	)
	if d.CI == "" {
		return out
	}
	out.Set("ci", d.CI)
	out.Set("workflow_path", d.WorkflowPath)
	if d.WorkflowStatus != "" {
		out.Set("workflow_status", d.WorkflowStatus)
	}
	if d.Workflow != "" {
		out.Set("workflow", d.Workflow)
	}
	if d.RootPath == "" {
		return out
	}
	out.Set("root_path", d.RootPath)
	if d.RootStatus != "" {
		out.Set("root_status", d.RootStatus)
	}
	if d.RootWorkflow != "" {
		out.Set("root_workflow", d.RootWorkflow)
	}
	if d.IncludeSnippet != "" {
		out.Set("include_snippet", d.IncludeSnippet)
	}
	return out
}

func fileValues(files []string) []any {
	out := make([]any, 0, len(files))
	for _, f := range files {
		out = append(out, f)
	}
	return out
}

type state struct { //nolint:govet // init service state is allocated once per invocation
	req       *Request
	ci        *ciProvider
	rootBody  []byte
	rootState string
	wfLost    []string
	wfKeep    string
	warnings  []string
	at        string
	next      string
	data      *Data
	exit      int
	share     []string
}

// Run executes `init --preset <chill|standard|strict> [--yes]`.
func Run(ctx context.Context, req *Request) (*Response, *core.RefusalError) {
	st := &state{req: req}
	if err := ctx.Err(); err != nil {
		return nil, st.refuse("canceled", "canceled before init completed")
	}
	if ref := st.runInit(ctx); ref != nil {
		return nil, ref
	}
	return st.response(), nil
}

func (st *state) warn(msg string) {
	st.warnings = append(st.warnings, msg)
	st.req.Warn(msg)
}

func (st *state) refuse(code, msg string) *core.RefusalError {
	return &core.RefusalError{Code: code, Message: core.Msgf("%s", msg), Warnings: st.warnings}
}

func (st *state) humanf(format string, args ...any) {
	if st.req.Human != nil {
		fmt.Fprintf(st.req.Human, format, args...)
	}
}

func (st *state) diagf(format string, args ...any) {
	if st.req.Diag != nil {
		fmt.Fprintf(st.req.Diag, format, args...)
	}
}

func (st *state) response() *Response {
	return &Response{
		At:       st.at,
		Next:     st.next,
		Data:     st.data,
		Warnings: st.warnings,
		ExitCode: st.exit,
	}
}

type presetVals struct {
	kbMin  string
	kbRate string
	panel  string
}

var presets = map[string]presetVals{
	"chill":    {kbMin: "10", kbRate: "0.7", panel: ""},
	"standard": {kbMin: "5", kbRate: "0.5", panel: "lead\nlens-1"},
	"strict":   {kbMin: "3", kbRate: "0.3", panel: "lead\nlens-1\nlens-2"},
}

// PresetValues lists every --preset value in the order the hints print them.
func PresetValues() []string {
	names := make([]string, 0, len(presets))
	for name := range presets {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

const (
	configName = "config.json"
	rulesName  = "kb.jsonl"
)

var targets = []string{configName, rulesName, gitignoreName}

func (st *state) reviewDot() string {
	return filepath.Join(st.req.RepoRootPath(), reviewDotName)
}

func (st *state) reviewPath(name string) string { return filepath.Join(st.reviewDot(), name) }

func (st *state) runInit(ctx context.Context) *core.RefusalError {
	vals, workflow, ref := st.plan()
	if ref != nil {
		return ref
	}
	if workflow != nil && st.req.Print {
		st.printWorkflow(vals, workflow)
		return nil
	}
	return st.writeScaffold(ctx, vals, workflow)
}

func (st *state) plan() (presetVals, []byte, *core.RefusalError) {
	vals, ref := st.resolvePreset()
	if ref != nil {
		return presetVals{}, nil, ref
	}
	if st.req.CI == "" {
		return vals, nil, st.unscopedRefusal()
	}
	ci, ok := LookupCI(st.req.CI)
	if !ok {
		return presetVals{}, nil, st.refuse(codeBadSettings,
			fmt.Sprintf("unknown --ci '%s' (want %s)", st.req.CI, CIValues()))
	}
	st.ci = ci
	workflow, ref := st.workflowFor()
	if ref != nil {
		return presetVals{}, nil, ref
	}
	if _, root, ok := RootFile(ci.name); ok {
		st.rootBody = root
	}
	return vals, workflow, nil
}

func (st *state) unscopedRefusal() *core.RefusalError {
	if st.req.CommentTrigger {
		return st.refuse(codeBadSettings, flagCommentTrigger+" needs --ci github")
	}
	for _, scoped := range []struct {
		name  string
		given bool
	}{
		{flagPrint, st.req.Print},
		{flagAgent, st.req.Agent != ""},
		{flagKeySecret, st.req.KeySecret != ""},
	} {
		if scoped.given {
			return st.refuse(codeBadSettings, scoped.name+" needs --ci "+CIValues())
		}
	}
	return nil
}

func (st *state) writeScaffold(ctx context.Context, vals presetVals, workflow []byte) *core.RefusalError {
	if st.req.Commander != nil {
		st.share = proposedShares(ctx, contenttree.Git{Cmdr: st.req.Commander, Root: st.req.RepoRootPath()})
	}
	controls, ref := st.controlsFor(vals)
	if ref != nil {
		return ref
	}
	wfStatus, ref := st.planWrites(controls, workflow)
	if ref != nil {
		return ref
	}
	code, done, ref := st.writeScaffoldFiles(controls, workflow, wfStatus)
	if ref != nil {
		return ref
	}
	if done {
		st.exit = code
		return nil
	}
	treeClean := st.reportTree(ctx)
	st.reportNext(vals, controls, treeClean, workflow, wfStatus)
	return nil
}

func (st *state) planWrites(controls []control, workflow []byte) (string, *core.RefusalError) {
	wfStatus, ref := st.workflowStatus(workflow)
	if ref != nil {
		return "", ref
	}
	if ref := st.planRootStatus(); ref != nil {
		return "", ref
	}
	st.previewScaffold(controls, workflow, wfStatus)
	return wfStatus, nil
}

func (st *state) writeScaffoldFiles(controls []control, workflow []byte, wfStatus string) (int, bool, *core.RefusalError) {
	code, done, ref := st.writeWithConfirm(controls, wfStatus)
	if ref != nil || done {
		return code, done, ref
	}
	if len(controls) > 0 {
		if ref := st.validateScaffold(); ref != nil {
			return 0, false, ref
		}
	}
	if ref := st.publishWorkflowIfAny(workflow, wfStatus); ref != nil {
		return 0, false, ref
	}
	return 0, false, st.publishRoot()
}

func (st *state) planRootStatus() *core.RefusalError {
	if st.rootBody == nil {
		return nil
	}
	state, ref := st.rootStatus()
	if ref != nil {
		return ref
	}
	st.rootState = state
	return nil
}

func (st *state) publishWorkflowIfAny(workflow []byte, status string) *core.RefusalError {
	if workflow == nil {
		return nil
	}
	return st.writeWorkflow(workflow, status)
}

func (st *state) workflowStatus(workflow []byte) (string, *core.RefusalError) {
	if workflow == nil {
		return "", nil
	}
	root, err := os.OpenRoot(st.req.RepoRootPath())
	if err != nil {
		return "", st.workflowRefusal()
	}
	defer root.Close()
	return st.confinedWorkflowStatus(root, workflow)
}

func (st *state) confinedWorkflowStatus(root *os.Root, workflow []byte) (string, *core.RefusalError) {
	for _, dir := range st.ci.dirs {
		present, ref := st.workflowDirPresent(root, dir)
		if ref != nil {
			return "", ref
		}
		if !present {
			return statusCreate, nil
		}
	}
	parent, err := readcommon.OpenDirectoryIn(root, st.ci.dirs[len(st.ci.dirs)-1])
	if err != nil {
		return "", st.workflowRefusal()
	}
	defer parent.Close()
	return st.workflowFileStatus(parent, workflow)
}

func (st *state) workflowDirPresent(root *os.Root, dir string) (bool, *core.RefusalError) {
	info, err := root.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil || !info.IsDir() {
		return false, st.workflowRefusal()
	}
	return true, nil
}

func (st *state) workflowFileStatus(parent *os.Root, workflow []byte) (string, *core.RefusalError) {
	info, err := parent.Lstat(st.ci.base)
	if errors.Is(err, fs.ErrNotExist) {
		return statusCreate, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return "", st.refuse(codeInitFailed,
			"init will not write "+st.ci.path()+": the path is not a regular file")
	}
	cur, ref := st.readConfinedWorkflow(parent)
	if ref != nil {
		return "", ref
	}
	if bytes.Equal(cur, workflow) {
		return statusKeep, nil
	}
	if !st.req.Force {
		return statusPresent, nil
	}
	st.wfLost = lostLines(cur, workflow)
	st.wfKeep = st.keepHint()
	return statusOverwrite, nil
}

func (st *state) readConfinedWorkflow(parent *os.Root) ([]byte, *core.RefusalError) {
	f, err := readcommon.OpenRegularNoSymlinkIn(parent, st.ci.base)
	if err != nil {
		return nil, st.workflowRefusal()
	}
	defer f.Close()
	cur, err := io.ReadAll(f)
	if err != nil {
		return nil, st.workflowRefusal()
	}
	return cur, nil
}

func (st *state) writeWorkflow(workflow []byte, status string) *core.RefusalError {
	switch status {
	case statusKeep:
		st.humanf("keep: %s (already up to date)\n", st.ci.path())
		return nil
	case statusPresent:
		st.warn(st.ci.path() + " is left alone: it is not what this version writes. " + st.replaceHint())
		return nil
	}
	parent, base, ref := st.workflowParent()
	if ref != nil {
		return ref
	}
	defer parent.Close()
	if ref := st.publishWorkflow(parent, base, workflow, status); ref != nil {
		return ref
	}
	st.humanf("wrote: %s\n", st.ci.path())
	return nil
}

func (st *state) publishWorkflow(parent *os.Root, base string, workflow []byte, status string) *core.RefusalError {
	if status == statusOverwrite {
		if err := atomic.WriteFileIn(parent, base, workflow); err != nil {
			return st.workflowRefusal()
		}
		return nil
	}
	if created, err := atomic.CreateFileModeIn(parent, base, workflow, workflowMode); err != nil || !created {
		return st.workflowRefusal()
	}
	return nil
}

func (st *state) workflowParent() (*os.Root, string, *core.RefusalError) {
	root, err := os.OpenRoot(st.req.RepoRootPath())
	if err != nil {
		return nil, "", st.workflowRefusal()
	}
	defer root.Close()
	for _, dir := range st.ci.dirs {
		if ref := st.createWorkflowDir(root, dir); ref != nil {
			return nil, "", ref
		}
	}
	parent, err := readcommon.OpenDirectoryIn(root, st.ci.dirs[len(st.ci.dirs)-1])
	if err != nil {
		return nil, "", st.workflowRefusal()
	}
	return parent, st.ci.base, nil
}

func (st *state) createWorkflowDir(root *os.Root, dir string) *core.RefusalError {
	info, err := root.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if mkErr := root.Mkdir(dir, scaffoldDirPerm); mkErr != nil {
			return st.workflowRefusal()
		}
		return nil
	}
	if err != nil || !info.IsDir() {
		return st.workflowRefusal()
	}
	return nil
}

func (st *state) workflowRefusal() *core.RefusalError {
	return st.refuse(codeInitFailed,
		"init could not write "+st.ci.path()+" (symlinked path, or storage not writable?)")
}

func (st *state) rootStatus() (string, *core.RefusalError) {
	root, err := os.OpenRoot(st.req.RepoRootPath())
	if err != nil {
		return "", st.rootRefusal()
	}
	defer root.Close()
	return st.confinedRootStatus(root, st.rootBody)
}

func (st *state) confinedRootStatus(root *os.Root, body []byte) (string, *core.RefusalError) {
	info, err := root.Lstat(st.ci.root.name)
	if errors.Is(err, fs.ErrNotExist) {
		return statusCreate, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return "", st.refuse(codeInitFailed,
			"init will not write "+st.ci.root.name+": the path is not a regular file")
	}
	cur, ref := st.readConfinedRoot(root)
	if ref != nil {
		return "", ref
	}
	if bytes.Equal(cur, body) {
		return statusKeep, nil
	}
	return statusPresent, nil
}

func (st *state) readConfinedRoot(root *os.Root) ([]byte, *core.RefusalError) {
	f, err := readcommon.OpenRegularNoSymlinkIn(root, st.ci.root.name)
	if err != nil {
		return nil, st.rootRefusal()
	}
	defer f.Close()
	cur, err := io.ReadAll(f)
	if err != nil {
		return nil, st.rootRefusal()
	}
	return cur, nil
}

func (st *state) publishRoot() *core.RefusalError {
	if st.rootBody == nil || st.rootState == "" {
		return nil
	}
	switch st.rootState {
	case statusKeep:
		st.humanf("keep: %s (already up to date)\n", st.ci.root.name)
		return nil
	case statusPresent:
		st.reportRootPresent()
		return nil
	}
	root, err := os.OpenRoot(st.req.RepoRootPath())
	if err != nil {
		return st.rootRefusal()
	}
	defer root.Close()
	created, err := atomic.CreateFileModeIn(root, st.ci.root.name, st.rootBody, workflowMode)
	if err != nil {
		return st.rootRefusal()
	}
	if !created {
		st.rootState = statusPresent
		st.reportRootPresent()
		return nil
	}
	st.humanf("wrote: %s\n", st.ci.root.name)
	return nil
}

func (st *state) reportRootPresent() {
	st.humanf("present: %s (left untouched)\n", st.ci.root.name)
	st.humanf("add this to %s:\n", st.ci.root.name)
	st.humanf(humanRaw, st.ci.root.include)
}

func (st *state) rootRefusal() *core.RefusalError {
	return st.refuse(codeInitFailed,
		"init could not write "+st.ci.root.name+" (symlinked path, or storage not writable?)")
}

func (st *state) printWorkflow(vals presetVals, workflow []byte) {
	if !st.req.Machine {
		st.printRendered(workflow)
	}
	st.at = st.req.TimeUTC()
	st.next = "write it with: " + st.spec().command() + st.forceNeeded(workflow)
	st.data = &Data{
		Preset:       st.req.Preset,
		KBMinJudged:  jq.Number(vals.kbMin),
		KBMaxFPRate:  jq.Number(vals.kbRate),
		CI:           st.req.CI,
		WorkflowPath: st.ci.path(),
		Workflow:     string(workflow),
	}
	if st.rootBody == nil {
		return
	}
	st.data.RootPath = st.ci.root.name
	st.data.RootWorkflow = string(st.rootBody)
	st.data.IncludeSnippet = st.ci.root.include
}

func (st *state) printRendered(workflow []byte) {
	if st.rootBody == nil {
		st.printBytes(workflow)
		return
	}
	st.humanf("--- %s (rendered) ---\n", st.ci.path())
	st.printBytes(workflow)
	st.humanf("--- %s (created only when absent; never overwritten) ---\n", st.ci.root.name)
	st.printBytes(st.rootBody)
	st.humanf("--- add this to an existing %s ---\n", st.ci.root.name)
	st.printBytes([]byte(st.ci.root.include))
}

func (st *state) printBytes(body []byte) {
	st.humanf(humanRaw, body)
}

// forceNeeded adds --force to the command that writes the printed file when
// another one is in its place, and says how to keep what that one runs.
func (st *state) forceNeeded(workflow []byte) string {
	cur := st.currentWorkflow()
	if cur == "" || cur == string(workflow) {
		return ""
	}
	if keep := st.keepHint(); keep != "" {
		st.warn(keep)
	}
	return forceFlag
}

// replaceHint is the way from a CI file that stays to the one of this version.
func (st *state) replaceHint() string {
	hint := st.spec().command() + " " + flagPrint + " prints the new one and writes nothing, --force replaces yours with it"
	if keep := st.keepHint(); keep != "" {
		hint += "; " + keep
	}
	return hint
}

func (st *state) writeWithConfirm(controls []control, wfStatus string) (int, bool, *core.RefusalError) {
	if code, stop, ref := st.confirmGate(controls, wfStatus); stop {
		return code, true, ref
	}
	if ref := st.createStateDir(); ref != nil {
		return 0, true, ref
	}
	if ref := st.writeControls(controls); ref != nil {
		return 0, true, ref
	}
	return 0, false, nil
}

func (st *state) confirmGate(controls []control, wfStatus string) (int, bool, *core.RefusalError) {
	touches := wfStatus == statusOverwrite || slices.ContainsFunc(controls, func(c control) bool {
		return c.status == statusAdd || c.status == statusOverwrite
	})
	switch {
	case st.req.Yes, !touches && wfStatus != statusPresent:
		return 0, false, nil
	case st.req.Interactive:
		if !touches {
			return 0, false, nil
		}
		code := st.confirm()
		return code, code != 0, nil
	case st.req.Force:
		return 0, false, nil
	}
	return 0, true, st.unconfirmed(controls, wfStatus)
}

func (st *state) unconfirmed(controls []control, wfStatus string) *core.RefusalError {
	if len(controls) == 0 {
		return st.refuse(CodeNeedsConfirm, "init changed nothing: "+st.ci.path()+" is not what this version writes. "+st.replaceHint())
	}
	msg := withYes + st.planned(controls, wfStatus) + ", and loses nothing"
	if wfStatus == statusPresent {
		msg += "; " + st.replaceHint()
	}
	return st.refuse(CodeNeedsConfirm, msg)
}

const withYes = "init changed nothing. With --yes it "

// YesHelps reports a needs-confirm refusal that --yes gets past with a change.
func YesHelps(ref *core.RefusalError) bool {
	return ref.Code == CodeNeedsConfirm && strings.HasPrefix(ref.Message, withYes)
}

func (st *state) createStateDir() *core.RefusalError {
	if err := storepath.MkdirAll(st.reviewDot(), scaffoldDirPerm); err != nil {
		return st.refuse(codeInitFailed,
			fmt.Sprintf("init failed: init could not create .verdict (storage writable?): %v", err))
	}
	return nil
}

func (st *state) resolvePreset() (presetVals, *core.RefusalError) {
	vals, ok := presets[st.req.Preset]
	if !ok {
		return presetVals{}, st.refuse(codeBadPreset,
			fmt.Sprintf("unknown --preset '%s' (want chill|standard|strict)", st.req.Preset))
	}
	return vals, nil
}

func (st *state) previewScaffold(controls []control, workflow []byte, wfStatus string) {
	st.humanf("init: preset %s (chill: unpinned/10/0.7, standard: "+
		"lead+1 lens/5/0.5, strict: lead+2 lenses/3/0.3)\n", st.req.Preset)
	for i := range controls {
		st.previewControl(&controls[i])
	}
	if len(st.share) > 0 && len(controls) > 0 && controls[0].status != statusAdd && controls[0].status != statusKeep {
		st.humanf("verify.share: %s (from the lockfile here) — verify reuses the installed directory instead of "+
			"installing on every run, but a stub planted there could make a command pass (only --sandbox makes "+
			"it read-only); delete the entry for a clean CI-like snapshot\n", strings.Join(st.share, ", "))
	}
	if workflow != nil {
		st.previewWorkflow(workflow, wfStatus)
	}
	if st.rootBody != nil {
		st.humanf("--- %s (%s) ---\n", st.ci.root.name, st.rootState)
		st.humanf(humanRaw, st.rootBody)
	}
}

func (st *state) previewWorkflow(workflow []byte, status string) {
	st.humanf("--- %s (%s) ---\n", st.ci.path(), status)
	switch status {
	case statusKeep, statusPresent:
		return
	case statusOverwrite:
		st.showLost(st.ci.path(), st.wfLost)
		if st.wfKeep != "" {
			st.warn(st.wfKeep)
		}
	}
	st.humanf(humanRaw, workflow)
}

func (st *state) confirm() int {
	st.diagf("Proceed? [y/N] ")
	if isYes(st.readAnswer()) {
		return 0
	}
	st.diagf("init: aborted, nothing changed\n")
	return 1
}

func (st *state) readAnswer() string {
	if st.req.ReadAnswer == nil {
		return ""
	}
	return st.req.ReadAnswer()
}

func isYes(ans string) bool {
	switch ans {
	case "y", "Y", "yes", "YES":
		return true
	default:
		return false
	}
}

func (st *state) writeControls(controls []control) *core.RefusalError {
	for i := range controls {
		c := &controls[i]
		if c.status == statusKeep {
			st.humanf("keep: .verdict/%s (already up to date)\n", c.name)
			continue
		}
		if ref := st.writeControl(c); ref != nil {
			return ref
		}
	}
	return nil
}

func (st *state) writeControl(c *control) *core.RefusalError {
	if err := st.storeControl(c); err != nil || !readcommon.IsFile(st.reviewPath(c.name)) {
		return st.cannotWriteControl(c.name)
	}
	if c.status == statusAdd {
		st.humanf("added to .verdict/%s: %s\n", c.name, strings.Join(c.added, ", "))
		return nil
	}
	st.humanf("wrote: .verdict/%s\n", c.name)
	return nil
}

func (st *state) storeControl(c *control) error {
	if c.name == rulesName && c.status == statusAdd {
		return kb.AppendRow(st.req.RepoRootPath(), c.tail) //nolint:wrapcheck // the caller names the file
	}
	return atomic.WriteFile(st.reviewPath(c.name), []byte(c.body))
}

func (st *state) cannotWriteControl(t string) *core.RefusalError {
	return st.refuse(codeInitFailed,
		fmt.Sprintf("init could not write .verdict/%s (storage writable?)", t))
}

func (st *state) reportTree(ctx context.Context) bool {
	raw, err := st.gitStatus(ctx)
	if err != nil {
		st.humanf("check-tree: not a git repo\n")
		st.warn("init completed, but this folder is not in a git repository: a review reads .verdict/ from a commit")
		return false
	}
	lines := trimTrailingBlanks(strings.Split(raw, newlineStr))
	own, others := st.splitDirt(dirtLines(lines))
	if len(own) > 0 {
		st.humanf("not committed yet; a review reads these from a commit, so commit them first:\n%s\n", strings.Join(own, newlineStr))
	}
	if len(others) > 0 {
		st.humanf("check-tree: dirty worktree — commit or stash first:\n%s\n", strings.Join(others, newlineStr))
		st.warn("init completed; the worktree has other uncommitted changes (see check-tree above)")
	}
	if len(own)+len(others) > 0 {
		return false
	}
	st.humanf("check-tree: clean (%d .verdict/ scratch line(s) ignored)\n", len(lines))
	return true
}

// splitDirt parts the files init looks after from everything else: right
// after a run those are new by design, and no fault of the worktree.
func (st *state) splitDirt(lines []string) (own, others []string) {
	mine := st.ownPaths()
	for _, line := range lines {
		if len(line) > statusPrefix && slices.Contains(mine, line[statusPrefix:]) {
			own = append(own, line)
		} else {
			others = append(others, line)
		}
	}
	return own, others
}

// statusPrefix is the width of the two state letters and the space git
// status --porcelain puts before a path.
const statusPrefix = 3

func (st *state) ownPaths() []string {
	var paths []string
	for _, name := range targets {
		paths = append(paths, reviewDotName+"/"+name)
	}
	if st.ci != nil {
		paths = append(paths, st.ci.path())
	}
	if st.rootBody != nil && st.rootState != statusPresent {
		paths = append(paths, st.ci.root.name)
	}
	return paths
}

func (st *state) reportNext(vals presetVals, controls []control, treeClean bool, workflow []byte, wfStatus string) {
	next := "pin real panel slugs in .verdict/config.json, then fetch"
	if workflow != nil {
		next = st.workflowNext(len(controls) > 0, wfStatus)
	}
	st.humanf("next: %s\n", next)
	st.at = st.req.TimeUTC()
	st.next = next
	statuses := make([]string, 0, len(controls))
	for i := range controls {
		statuses = append(statuses, controls[i].name+":"+controls[i].status)
	}
	st.data = &Data{
		Preset:         st.req.Preset,
		KBMinJudged:    jq.Number(vals.kbMin),
		KBMaxFPRate:    jq.Number(vals.kbRate),
		Files:          statuses,
		CheckTreeClean: treeClean,
	}
	if workflow != nil {
		st.data.CI = st.req.CI
		st.data.WorkflowPath = st.ci.path()
		st.data.WorkflowStatus = wfStatus
	}
	if st.rootBody != nil {
		st.data.RootPath = st.ci.root.name
		st.data.RootStatus = st.rootState
		st.data.IncludeSnippet = st.ci.root.include
	}
}

func (st *state) workflowNext(controls bool, status string) string {
	commit, with := "commit "+st.ci.path(), ""
	if controls {
		with = " with .verdict/"
	}
	switch {
	case st.rootBody == nil:
		commit += with
	case st.rootState == statusPresent:
		commit += with + ", add the include to " + st.ci.root.name + " yourself"
	default:
		commit += " and " + st.ci.root.name + with
	}
	return st.withAgent(commit, status) + ", set the " + st.ci.variableStore() + " VERDICT_VERSION to a release with " +
		"run --agent, then open a " + st.ci.prNoun()
}

// withAgent adds what the generated workflow needs around it. A file that
// init left alone can run another agent with another key, so nothing is
// claimed about that one.
func (st *state) withAgent(commit, status string) string {
	spec := st.spec()
	opts, ref := wiredOptions(spec.Agent, spec.KeySecret)
	if ref != nil || status == statusPresent {
		return commit
	}
	return st.ci.installNext(spec.Agent) + commit + st.ci.keyNext(opts.keySecret)
}

func presetFiles(vals presetVals, share ...string) map[string]string {
	return map[string]string{
		configName:    presetConfig(vals, share),
		rulesName:     kbStarter(),
		gitignoreName: gitignoreBody,
	}
}

func presetConfig(vals presetVals, share []string) string {
	var sb strings.Builder
	sb.WriteString("{\n  \"schema_version\": \"1\",\n  \"defaults\": " + presetDefaults(vals))
	if len(share) > 0 {
		sb.WriteString(",\n  \"verify\": {\n    \"share\": " + quotedList(share) + "\n  }")
	}
	sb.WriteString("\n}")
	return sb.String()
}

func presetDefaults(vals presetVals) string {
	return settingsText(defaultSettings(vals), "    ")
}

func defaultSettings(vals presetVals) []setting {
	policy := setting{keyKBPolicy, settingsText(policySettings(vals), "      ")}
	if vals.panel == "" {
		return []setting{policy}
	}
	return []setting{{"panel", quotedList(strings.Split(vals.panel, newlineStr))}, policy}
}

func policySettings(vals presetVals) []setting {
	return []setting{{"min_judged", vals.kbMin}, {"max_fp_rate", vals.kbRate}}
}

func settingsText(settings []setting, indent string) string {
	lines := make([]string, 0, len(settings))
	for _, s := range settings {
		lines = append(lines, indent+strconv.Quote(s.key)+": "+s.text)
	}
	return "{\n" + strings.Join(lines, ",\n") + newlineStr + indent[2:] + "}"
}

func quotedList(items []string) string {
	quoted := make([]string, 0, len(items))
	for _, item := range items {
		quoted = append(quoted, strconv.Quote(item))
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

const gitignoreName = ".gitignore"

const gitignoreBody = "/state/\n/backtest/\n/index/\nincidents.jsonl.lock\nkb.jsonl.lock\nreverts.jsonl.lock"

func kbStarter() string {
	first := `{"id":"check-error-paths",` +
		`"rule":"Check error paths on every awaited call before approving",` +
		`"scope":"src/*.ts,src/*.js","provenance":"starter",` +
		`"rigor":"pointed","hits":0,"false_hits":0,"judged":0,"status":"active"}`
	second := `{"id":"verify-before-claim",` +
		`"rule":"Verify every addressed claim with the repo's own verify command ` +
		`before marking addressed",` +
		`"scope":"*","provenance":"starter",` +
		`"rigor":"walked","hits":0,"false_hits":0,"judged":0,"status":"active"}`
	return first + newlineStr + second
}

func (st *state) validateScaffold() *core.RefusalError {
	raw, err := os.ReadFile(st.reviewPath(configName))
	if err != nil {
		return &core.RefusalError{Code: codeInitFailed, Message: "scaffolded .verdict/config.json is unreadable after write"}
	}
	if _, ref := config.Parse(raw); ref != nil {
		return &core.RefusalError{Code: codeBadBudget, Message: core.Msgf(
			"scaffolded .verdict/config.json does not validate: %s", ref.Message)}
	}
	return st.checkKB()
}

func (st *state) checkKB() *core.RefusalError {
	kbRaw, err := os.ReadFile(st.reviewPath("kb.jsonl"))
	if err != nil {
		return &core.RefusalError{
			Code:    codeBadSettings,
			Message: "scaffolded .verdict/kb.jsonl is not valid JSONL",
		}
	}
	vals, err := jq.DecodeSlurp(strings.NewReader(string(kbRaw)))
	if err != nil {
		return &core.RefusalError{
			Code:    codeBadSettings,
			Message: "scaffolded .verdict/kb.jsonl is not valid JSONL",
		}
	}
	if countObjects(vals) == 0 {
		return &core.RefusalError{
			Code:    codeBadSettings,
			Message: "scaffolded .verdict/kb.jsonl carries no rule rows",
		}
	}
	return nil
}

func countObjects(vals []any) int {
	objects := 0
	for _, v := range vals {
		if _, ok := v.(map[string]any); ok {
			objects++
		}
	}
	return objects
}

func (st *state) gitStatus(ctx context.Context) (string, error) {
	if st.req.Commander == nil {
		return "", errNoCommander
	}
	res, err := st.req.Commander.Run(ctx, &core.Command{
		Argv: gitcmd.Argv(st.req.RepoRootPath(), "status", "--porcelain", "--untracked-files=all"),
		Env:  gitcmd.Env(nil),
	})
	if err != nil {
		//nolint:wrapcheck // the commander error is only a non-zero signal; check-tree reads "not a git repo"
		return "", err
	}
	if res.ExitCode != 0 {
		return "", res.ExitFailure("git") //nolint:wrapcheck // locally constructed exit-status error
	}
	return res.Stdout, nil
}

func trimTrailingBlanks(lines []string) []string {
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func dirtLines(lines []string) []string {
	var restLines []string
	for _, ln := range lines {
		if isOwnScratch(ln) {
			continue
		}
		restLines = append(restLines, ln)
	}
	return restLines
}

func isOwnScratch(line string) bool {
	if !ownRe.MatchString(line) {
		return false
	}
	if _, after, ok := strings.CutLast(line, initRenameSep); ok {
		return ownTargetRe.MatchString(after)
	}
	return true
}

const initRenameSep = " -> "

var ownRe = regexp.MustCompile(`^.. \.verdict/state/`)

var ownTargetRe = regexp.MustCompile(`^\.verdict/state/`)

var errNoCommander = scaffoldError("no commander injected")

type scaffoldError string

func (e scaffoldError) Error() string { return string(e) }
