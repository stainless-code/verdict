package query

import (
	"bytes"
	"context"
	"path/filepath"

	"github.com/stainless-code/verdict/internal/core"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/kb"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// Finding is one stored finding as an interactive surface presents it.
type Finding struct {
	// Record is the store record `show` returns, unchanged.
	Record *jq.Obj
	// Check is the bundle's patch check when it is this finding's, else nil.
	Check *FindingCheck
	// OtherCheck is the sig of the finding patch.json's check names when that
	// is not this one, else empty.
	OtherCheck string
	// Rules are the knowledge-base rows the finding's `kb` ids name, in the
	// finding's order.
	Rules []RuleRef
}

// FindingCheck is the verify command patch.json holds for a finding.
type FindingCheck struct {
	Command string
	// Status is report's `data.patch.verifyStatus`, empty when no run is
	// claimed.
	Status string
	// Named is whether patch.json named this finding (findingSig or sig)
	// rather than leaving the check unattributed.
	Named bool
}

// RuleRef is one KB-ID and the committed row that defines it.
type RuleRef struct {
	ID string
	// Path is root-relative, empty with Line 0 when the root's knowledge base
	// holds no row for the id.
	Path string
	Line int
}

// Finding reads one finding for presentation: the record `show` returns, the
// check `report` grades, and the rows its KB-IDs name. A policy-withheld
// finding answers not-found, as a copy does. Read-only.
func (l *Layer) Finding(ctx context.Context, rootID, bundle, sig string) (*Finding, error) {
	stored, err := l.storedRecord(ctx, rootID, bundle, sig)
	if err != nil {
		return nil, err
	}
	out := &Finding{
		Record: stored.record,
		Rules:  ruleRefs(stored.root, stored.record),
	}
	if err := l.readCheck(ctx, stored, bundle, out); err != nil {
		return nil, err
	}
	return out, nil
}

// AcceptRationale is the rationale the copied `triage` command
// carries, read from the record alone: an accept writes only the
// findings store, so an unreadable patch.json does not block it.
func (l *Layer) AcceptRationale(ctx context.Context, rootID, bundle, sig string) (string, error) {
	stored, err := l.storedRecord(ctx, rootID, bundle, sig)
	if err != nil {
		return "", err
	}
	return triageRationale(stored.record), nil
}

// storedFinding is one record a surface may publish, with where it was read.
type storedFinding struct {
	resp   *core.ShowResponse
	record *jq.Obj
	dir    string
	root   Root
}

// storedRecord resolves one served finding. A sig the store does not hold is
// not found, not a product refusal.
func (l *Layer) storedRecord(ctx context.Context, rootID, bundle, sig string) (*storedFinding, error) {
	root, ok := l.rootByID(rootID)
	if !ok {
		return nil, ErrNotFound
	}
	dir, ok, ref := l.resolve(root, bundle)
	if ref != nil {
		return nil, ref
	}
	if !ok {
		return nil, ErrNotFound
	}
	read := core.ReadRequest{
		Runtime:  l.runtimeFor(),
		Repo:     bundleRepo(dir),
		Pr:       bundle,
		RepoRoot: root.Path,
	}
	resp, refusal := reportcore.RunShow(ctx, &core.ShowRequest{ReadRequest: read, Sig: sig})
	if refusal != nil {
		if refusal.Code == "unknown-sig" {
			return nil, ErrNotFound
		}
		//nolint:wrapcheck // the typed refusal is the product error the transport renders.
		return nil, refusal
	}
	rec, err := copyableRecord(resp)
	if err != nil {
		return nil, err
	}
	return &storedFinding{resp: resp, record: rec, dir: dir, root: root}, nil
}

// readCheck reads the patch check from the composed report, so its status is
// the one `report`, `serve`, and `acp` show. A patch that names another
// finding is not this one's check.
func (l *Layer) readCheck(ctx context.Context, stored *storedFinding, bundle string, out *Finding) error {
	flags := l.detailFlags()
	resp, ref, _ := l.cached(ctx, stored.root, bundle, stored.dir, "", &flags)
	if ref != nil {
		return ref
	}
	patch, ok := resp.Data.Patch.(*jq.Obj)
	if !ok {
		return nil
	}
	command := firstText(patch, "verifyCmd")
	if command == "" {
		return nil
	}
	entries, err := readcommon.LoadFindings(stored.dir)
	if err != nil {
		//nolint:wrapcheck // the typed refusal is the product error the transport renders.
		return err
	}
	named := reportcore.NamedFinding(patch, entries)
	if named != "" && named != firstText(stored.record, "sig") {
		out.OtherCheck = named
		return nil
	}
	out.Check = &FindingCheck{Command: command, Status: firstText(patch, "verifyStatus"), Named: named != ""}
	return nil
}

// ruleRefs places each of a record's KB-IDs in the root's knowledge base.
func ruleRefs(root Root, rec *jq.Obj) []RuleRef {
	ids := kbIDs(rec)
	if len(ids) == 0 {
		return nil
	}
	lines := ruleLines(root)
	out := make([]RuleRef, 0, len(ids))
	for _, id := range ids {
		ref := RuleRef{ID: id}
		if line := lines[id]; line > 0 {
			ref.Path, ref.Line = kb.File, line
		}
		out = append(out, ref)
	}
	return out
}

// kbIDs are the non-empty strings of a record's `kb` list.
func kbIDs(rec *jq.Obj) []string {
	value, _ := rec.Get("kb")
	list, ok := value.([]any)
	if !ok {
		return nil
	}
	var ids []string
	for _, entry := range list {
		if id, ok := entry.(string); ok && id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// ruleLines maps each KB-ID to its first line in the root's knowledge base.
// A store that is absent, over its cap, not a regular file, or outside the
// root places no id: the ids still read, without a link.
func ruleLines(root Root) map[string]int {
	path := filepath.Join(root.Path, filepath.FromSlash(kb.File))
	if !insideRoot(root.Path, path) {
		return nil
	}
	raw, err := readcommon.ReadRegularCapped(path, jq.MaxKBBytes)
	if err != nil {
		return nil
	}
	out := map[string]int{}
	for i, row := range bytes.Split(raw, []byte("\n")) {
		if id := ruleID(row); id != "" && out[id] == 0 {
			out[id] = i + 1
		}
	}
	return out
}

// ruleID is the id one knowledge-base row defines, "" for a line that holds no
// row.
func ruleID(row []byte) string {
	doc, err := jq.DecodeOrdered(row)
	if err != nil {
		return ""
	}
	if obj, ok := doc.(*jq.Obj); ok {
		return firstText(obj, "id")
	}
	return ""
}
