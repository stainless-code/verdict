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
	Record     *jq.Obj
	Check      *FindingCheck
	OtherCheck string
	Rules      []RuleRef
}

// FindingCheck is the verify command patch.json holds for a finding.
type FindingCheck struct {
	Command string
	Status  string
	Named   bool
}

// RuleRef is one KB-ID and the committed row that defines it.
type RuleRef struct {
	ID   string
	Path string
	Line int
}

// Finding reads one finding for presentation: the record `show` returns, the
// check `report` grades, and the rows its KB-IDs name.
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

type storedFinding struct {
	resp   *core.ShowResponse
	record *jq.Obj
	dir    string
	root   Root
}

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
