// Package skill is the transport-neutral `verdict skill` service: serve the
// embedded SKILL.md, list the payload, and install it with a receipt. This
// package never writes stdout/stderr or exits.
package skill

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	pathpkg "path"
	"path/filepath"
	"slices"
	"strings"

	skillfs "github.com/stainless-code/verdict"
	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

// Payload, receipt, and install status vocabulary.
const (
	Name          = "verdict"
	ReceiptName   = ".verdict-managed"
	StatusCreate  = "create"
	StatusUpdate  = "update"
	StatusKeep    = "keep"
	StatusBlocked = "blocked"
)

const (
	codeBadDir     = "skill-bad-dir"
	codeNoHome     = "skill-no-home"
	codeBadAgent   = "skill-unknown-agent"
	codeForeign    = "skill-dir-foreign"
	codeTargetFile = "skill-target-file"
	codeConflict   = "skill-foreign-conflict"
	codeInstall    = "skill-install-failed"
	codeRead       = "skill-read-failed"
	codePath       = "skill-path-not-inventory"
	codeNotInstall = "skill-not-installed"
	codeCanceled   = "canceled"
	dirPerm        = 0o755
)

const (
	payloadPromptsDir    = "prompts"
	payloadReferencesDir = "references"
	payloadSchemasDir    = "schemas"
	payloadPacksDir      = "packs"
	payloadScriptsDir    = "scripts"
)

const targetRoot = "."

const agentShared = "agents"

func supportedAgents() []string {
	var rows []agentcatalog.Agent
	for _, row := range agentcatalog.All() {
		if row.Skills != nil {
			rows = append(rows, row)
		}
	}
	slices.SortFunc(rows, func(a, b agentcatalog.Agent) int { return cmp.Compare(a.Skills.Order, b.Skills.Order) })
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row.Name)
	}
	return names
}

// Request is one skill invocation. Dir/Agent/Force/DryRun are read only by
// install; Version is stamped into the inventory and the receipt. Rerun is the
// caller's own spelling of this invocation with --force, for a refusal to name.
type Request struct {
	*core.Runtime
	Version string
	Dir     string
	Agent   string
	Rerun   string
	Force   bool
	DryRun  bool
}

// Inventory is the served skill metadata plus its embedded file list.
type Inventory struct {
	Name    string
	Version string
	Files   []string
}

// Plan is an install preview or outcome. Agent names the target's agent in a
// --detect run and is empty for a single-target install.
type Plan struct {
	Name           string
	Version        string
	Agent          string
	Target         string
	Status         string
	ReceiptVersion string
	Files          []string
	Changed        []string
	Written        int
	ReceiptUpdated bool
	TargetFile     bool
}

// Show returns the embedded Procedure index bytes.
func Show(_ context.Context, _ *Request) ([]byte, *core.RefusalError) {
	body, err := skillfs.Read(skillfs.ProcedureMD)
	if err != nil {
		return nil, refuse(codeRead, err.Error())
	}
	return body, nil
}

// ShowFile returns one embedded payload file by its slash path. The path must
// be in the payload inventory; a traversal, absolute, or unknown path refuses
// skill-path-not-inventory.
func ShowFile(ctx context.Context, req *Request, path string) ([]byte, *core.RefusalError) {
	inv, ref := List(ctx, req)
	if ref != nil {
		return nil, ref
	}
	if !inventoryPath(path) || !slices.Contains(inv.Files, path) {
		return nil, refuse(codePath, "not an embedded skill path: "+path)
	}
	body, err := skillfs.Read(path)
	if err != nil {
		return nil, refuse(codeRead, err.Error())
	}
	return body, nil
}

func inventoryPath(path string) bool {
	if path == "" || strings.HasPrefix(path, "/") {
		return false
	}
	clean := pathpkg.Clean(path)
	return clean == path && clean != "." && clean != ".." && !strings.HasPrefix(clean, "../")
}

var stubFiles = []string{"NOTICE.md", skillfs.SkillMD, "scripts/verdict"}

// InstallInventory returns the installable three-file inventory with the
// served name and version.
func InstallInventory(req *Request) Inventory {
	return Inventory{Name: Name, Version: req.version(), Files: slices.Clone(stubFiles)}
}

// List returns the full served inventory (paths sorted).
func List(_ context.Context, req *Request) (Inventory, *core.RefusalError) {
	files, err := skillfs.Paths()
	if err != nil {
		return Inventory{}, refuse(codeRead, err.Error())
	}
	return Inventory{Name: Name, Version: req.version(), Files: files}, nil
}

// Install plans one install and, unless DryRun, applies it. A foreign target
// refuses typed unless Force; nothing foreign is ever replaced. Keep refreshes
// only a skewed receipt.
func Install(ctx context.Context, req *Request) (Plan, *core.RefusalError) {
	if err := ctx.Err(); err != nil {
		return Plan{}, refuse(codeCanceled, "canceled before skill install completed")
	}
	plan, ref := planInstall(ctx, req)
	if ref != nil {
		return Plan{}, ref
	}
	if req.DryRun {
		return plan, nil
	}
	if ref := prepare(req, &plan); ref != nil {
		return Plan{}, ref
	}
	if ref := apply(req, &plan); ref != nil {
		return Plan{}, ref
	}
	return plan, nil
}

func prepare(req *Request, plan *Plan) *core.RefusalError {
	if plan.TargetFile {
		return refuse(codeTargetFile, plan.Target+" exists and is not a directory; refusing to replace it")
	}
	if plan.Status == StatusBlocked && !req.Force {
		return refuse(codeForeign, plan.Target+" is a non-verdict skill dir (no "+ReceiptName+
			" receipt); "+req.forceRerun()+" to write only verdict's payload files")
	}
	kind, ref := inspectTarget(plan.Target)
	if ref != nil {
		return ref
	}
	if kind == targetMissing {
		return checkCreatable(plan.Target)
	}
	root, ref := openTargetDir(plan.Target)
	if ref != nil {
		return ref
	}
	defer func() { _ = root.Close() }()
	if ref := preflight(root, plan.Target, plan.Files); ref != nil {
		return ref
	}
	return checkWritable(root, plan, req.version())
}

func checkCreatable(target string) *core.RefusalError {
	parent, found := nearestExistingDir(target)
	if !found || writableDir(parent) {
		return nil
	}
	return refuse(codeInstall, "cannot install into "+target+": "+parent+" is not writable")
}

func nearestExistingDir(target string) (string, bool) {
	for dir := filepath.Dir(target); ; {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

func checkWritable(root *os.Root, plan *Plan, version string) *core.RefusalError {
	for _, dir := range writeDirs(root, plan, version) {
		path := filepath.Join(plan.Target, dir)
		if !writableDir(path) {
			return refuse(codeInstall, "cannot install into "+plan.Target+": "+path+" is not writable")
		}
	}
	return nil
}

func writeDirs(root *os.Root, plan *Plan, version string) []string {
	if plan.Status == StatusKeep && plan.ReceiptVersion == version {
		return nil
	}
	dirs := []string{targetRoot}
	if plan.Status == StatusKeep {
		return dirs
	}
	seen := map[string]bool{targetRoot: true}
	for _, rel := range plan.Files {
		dir := existingAncestor(root, filepath.FromSlash(rel))
		if seen[dir] {
			continue
		}
		seen[dir] = true
		dirs = append(dirs, dir)
	}
	return dirs
}

func existingAncestor(root *os.Root, name string) string {
	dir := filepath.Dir(name)
	for dir != targetRoot {
		if info, err := root.Stat(dir); err == nil && info.IsDir() {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	return targetRoot
}

func planInstall(ctx context.Context, req *Request) (Plan, *core.RefusalError) {
	if err := ctx.Err(); err != nil {
		return Plan{}, refuse(codeCanceled, "canceled before skill install completed")
	}
	files := InstallInventory(req)
	target, ref := req.target()
	if ref != nil {
		return Plan{}, ref
	}
	return planAt(files, target)
}

func planAt(files Inventory, target string) (Plan, *core.RefusalError) {
	plan := Plan{
		Name: files.Name, Version: files.Version, Target: target, Files: files.Files,
	}
	kind, ref := inspectTarget(target)
	if ref != nil {
		return Plan{}, ref
	}
	if kind == targetMissing {
		plan.Status = StatusCreate
		plan.Changed = append([]string(nil), files.Files...)
		return plan, nil
	}
	if kind == targetBlocked {
		plan.Status = StatusBlocked
		plan.TargetFile = true
		return plan, nil
	}
	root, ref := openTargetDir(target)
	if ref != nil {
		return Plan{}, ref
	}
	defer func() { _ = root.Close() }()
	if ref := preflight(root, target, files.Files); ref != nil {
		return Plan{}, ref
	}
	version, owned := readReceiptRoot(root)
	if !owned {
		plan.Status = StatusBlocked
		return plan, nil
	}
	plan.ReceiptVersion = version
	plan.Changed = changedFiles(root, files.Files)
	if len(plan.Changed) == 0 {
		plan.Status = StatusKeep
	} else {
		plan.Status = StatusUpdate
	}
	return plan, nil
}

type targetKind int

const (
	targetMissing targetKind = iota
	targetDir
	targetBlocked
)

func inspectTarget(target string) (targetKind, *core.RefusalError) {
	info, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return targetMissing, nil
	}
	if err != nil {
		return targetBlocked, refuse(codeInstall, fmt.Sprintf("cannot inspect %s: %s", target, err))
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return targetBlocked, refuse(codeTargetFile, target+" is a symlink; refusing to install through it")
	}
	if !info.IsDir() {
		return targetBlocked, nil
	}
	return targetDir, nil
}

func openTargetDir(target string) (*os.Root, *core.RefusalError) {
	kind, ref := inspectTarget(target)
	if ref != nil {
		return nil, ref
	}
	if kind == targetBlocked {
		return nil, refuse(codeTargetFile, target+" exists and is not a directory; refusing to replace it")
	}
	root, err := os.OpenRoot(target)
	if err != nil {
		return nil, refuse(codeInstall, fmt.Sprintf("cannot inspect %s: %s", target, err))
	}
	return root, nil
}

func ensureTargetRoot(target string) (*os.Root, *core.RefusalError) {
	kind, ref := inspectTarget(target)
	if ref != nil {
		return nil, ref
	}
	if kind == targetMissing {
		if err := storepath.MkdirAll(target, dirPerm); err != nil {
			return nil, refuse(codeInstall, fmt.Sprintf("cannot create %s: %s", target, err))
		}
	}
	return openTargetDir(target)
}

func (req *Request) forceRerun() string {
	if req.Rerun == "" {
		return "re-run with --force"
	}
	return "re-run `" + req.Rerun + "`"
}

func (req *Request) target() (string, *core.RefusalError) {
	if req.Dir != "" {
		if !filepath.IsAbs(req.Dir) {
			return "", refuse(codeBadDir, "--dir must be an absolute skills dir: "+req.Dir)
		}
		return filepath.Join(req.Dir, Name), nil
	}
	agent := req.Agent
	if agent == "" {
		agent = agentShared
	}
	dir, known := req.agentDir(agent)
	if !known {
		return "", refuse(codeBadAgent,
			fmt.Sprintf("unknown agent %q (want one of %s)", agent, strings.Join(supportedAgents(), ", ")))
	}
	if dir == "" {
		return "", refuse(codeNoHome,
			"--agent needs an absolute HOME (or CLAUDE_CONFIG_DIR/CODEX_HOME) to resolve the skills dir; pass --dir instead")
	}
	return filepath.Join(dir, Name), nil
}

func (req *Request) resolvedTarget(agent string) (string, *core.RefusalError) {
	at := *req
	at.Agent = agent
	target, ref := at.target()
	if ref != nil {
		return "", ref
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return "", refuse(codeInstall, fmt.Sprintf("cannot resolve %s: %s", target, err))
	}
	return filepath.Clean(abs), nil
}

func (req *Request) agentDir(agent string) (string, bool) {
	row, ok := agentcatalog.Lookup(agent)
	if !ok || row.Skills == nil {
		return "", false
	}
	return req.skillsDir(row.Skills), true
}

func (req *Request) skillsDir(spec *agentcatalog.Skills) string {
	base := req.env("HOME")
	if !filepath.IsAbs(base) {
		base = ""
	}
	parts := spec.Parts
	if spec.Base == "config" {
		base = req.configBase(base)
	}
	if override := req.env(spec.Env); spec.Env != "" && override != "" {
		base = override
		parts = parts[1:]
	}
	return joinBase(base, parts...)
}

func (req *Request) configBase(home string) string {
	if dir := req.env("XDG_CONFIG_HOME"); filepath.IsAbs(dir) {
		return dir
	}
	return joinBase(home, ".config")
}

func joinBase(base string, parts ...string) string {
	if base == "" {
		return ""
	}
	return filepath.Join(append([]string{base}, parts...)...)
}

func apply(req *Request, plan *Plan) *core.RefusalError {
	if plan.Status == StatusKeep {
		return refreshReceipt(req, plan)
	}
	root, ref := ensureTargetRoot(plan.Target)
	if ref != nil {
		return ref
	}
	defer func() { _ = root.Close() }()
	for _, rel := range plan.Files {
		if err := writePayload(root, plan.Target, rel); err != nil {
			return err
		}
	}
	if err := writeReceipt(root, req.version(), req.TimeUTC()); err != nil {
		return refuse(codeInstall, fmt.Sprintf("cannot write %s/%s: %s", plan.Target, ReceiptName, err))
	}
	plan.Written = len(plan.Files)
	plan.ReceiptVersion = req.version()
	return nil
}

func refreshReceipt(req *Request, plan *Plan) *core.RefusalError {
	if plan.ReceiptVersion == req.version() {
		return nil
	}
	root, ref := openTargetDir(plan.Target)
	if ref != nil {
		return ref
	}
	defer func() { _ = root.Close() }()
	if err := writeReceipt(root, req.version(), req.TimeUTC()); err != nil {
		return refuse(codeInstall, fmt.Sprintf("cannot refresh %s/%s: %s", plan.Target, ReceiptName, err))
	}
	plan.ReceiptVersion = req.version()
	plan.ReceiptUpdated = true
	return nil
}

func writePayload(root *os.Root, target, rel string) *core.RefusalError {
	body, err := skillfs.Read(rel)
	if err != nil {
		return refuse(codeRead, err.Error())
	}
	name := filepath.FromSlash(rel)
	dir := filepath.Dir(name)
	if err := root.MkdirAll(dir, dirPerm); err != nil {
		return refuse(codeInstall, fmt.Sprintf("cannot create %s: %s", filepath.Join(target, dir), err))
	}
	if err := atomic.WriteFileModeIn(root, name, body, skillfs.Mode(rel)); err != nil {
		return refuse(codeInstall, fmt.Sprintf("cannot write %s: %s", filepath.Join(target, name), err))
	}
	return nil
}

func preflight(root *os.Root, target string, files []string) *core.RefusalError {
	if ref := preflightDirs(root, target); ref != nil {
		return ref
	}
	return preflightFiles(root, target, append(slices.Clone(files), ReceiptName))
}

func preflightDirs(root *os.Root, target string) *core.RefusalError {
	for _, dir := range []string{payloadPromptsDir, payloadSchemasDir, payloadPacksDir, payloadScriptsDir, payloadReferencesDir} {
		info, ref := payloadStat(root, target, dir)
		if ref != nil {
			return ref
		}
		if info != nil && !info.IsDir() {
			return refuse(codeConflict, filepath.Join(target, dir)+" exists and is not a directory; refusing to replace it")
		}
	}
	return nil
}

func preflightFiles(root *os.Root, target string, files []string) *core.RefusalError {
	for _, rel := range files {
		name := filepath.FromSlash(rel)
		info, ref := payloadStat(root, target, name)
		if ref != nil {
			return ref
		}
		if info != nil && info.IsDir() {
			return refuse(codeConflict, filepath.Join(target, name)+" is a directory; refusing to replace it")
		}
	}
	return nil
}

func payloadStat(root *os.Root, target, name string) (os.FileInfo, *core.RefusalError) {
	path := filepath.Join(target, name)
	info, err := root.Stat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, refuse(codeConflict, path+" is not a writable path inside the skill dir; "+
			"refusing to write through it ("+err.Error()+")")
	}
	return info, nil
}

func changedFiles(root *os.Root, files []string) []string {
	var changed []string
	for _, rel := range files {
		want, err := skillfs.Read(rel)
		if err != nil {
			changed = append(changed, rel)
			continue
		}
		got, err := root.ReadFile(filepath.FromSlash(rel))
		if err != nil || !bytes.Equal(got, want) {
			changed = append(changed, rel)
		}
	}
	return changed
}

func readReceiptRoot(root *os.Root) (string, bool) {
	raw, err := root.ReadFile(ReceiptName)
	if err != nil {
		return "", false
	}
	return parseReceipt(raw)
}

func parseReceipt(raw []byte) (string, bool) {
	doc, err := jq.DecodeObject(raw)
	if err != nil || doc["tool"] != Name {
		return "", false
	}
	return jq.StrOf(doc["version"]), true
}

func writeReceipt(root *os.Root, version, now string) error {
	doc := jq.NewObj("tool", Name, "version", version, "installed_at", now)
	//nolint:wrapcheck // the caller maps the sealed write error to a skill-install-failed refusal
	return atomic.WriteFileIn(root, ReceiptName, []byte(doc.MarshalPretty()+"\n"))
}

func (req *Request) version() string {
	if req.Version == "" {
		return core.VersionUnknown
	}
	return req.Version
}

func (req *Request) env(key string) string {
	if req.Runtime == nil {
		return ""
	}
	return req.Env[key]
}

func refuse(code, message string) *core.RefusalError {
	return &core.RefusalError{Code: code, Message: core.Msgf("%s", message)}
}
