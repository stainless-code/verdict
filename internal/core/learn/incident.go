package learncore

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/incident"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	incidentNoteMaxBytes = 2000
	shortShaLen          = 7
)

const (
	msgIncidentNeedsMode = "learn: --sha, --path, --note, --url, and --at belong to --incident <bundle>"
	msgIncidentBadName   = "refusing learn: --incident '%s' is not a bundle name"
	msgIncidentMissing   = "learn: no bundle directory %s (fetch or record it first)"
	msgIncidentFindings  = "learn: bundle %s carries no findings.json (post or record the review first)"
	msgIncidentSha       = "refusing learn: --sha '%s' is not 7-40 lowercase hex digits"
	msgIncidentPaths     = "refusing learn: --incident needs at least one --path"
	msgIncidentNote      = "refusing learn: --note is over %d bytes"
	msgIncidentURL       = "refusing learn: --url must be an http(s) URL"
	msgIncidentAt        = "refusing learn: --at '%s' is not RFC 3339"
	msgWriteIncident     = "learn could not write %s: %v"
	msgCorruptIncident   = "incident ledger %s is unreadable (restore from backup or fix the bad line)"
	msgBusyIncident      = "incident ledger %s is being written by another attach (retry in a moment)"
	msgFullIncident      = "refusing learn: %s would pass the %d-byte read cap (trim rows from the ledger first)"
	msgWriteIgnore       = "learn could not bring %s/.verdict/.gitignore to the tracked ignore contract: %v"
)

const nextIncident = "run 'trend --incidents' to measure the miss rate over attached incidents"

type incidentInput struct { //nolint:govet // every field holds a pointer; the grouping documents the attach
	paths  []string
	note   *string
	url    *string
	bundle string
	sha    string
	at     string
}

func (st *state) runIncident() *core.RefusalError {
	in, ref := st.validateIncident()
	if ref != nil {
		return ref
	}
	row, attached, ref := st.attachIncident(in.row())
	if ref != nil {
		return ref
	}
	st.next = nextIncident
	doc := incident.Doc(row)
	doc.Set(fieldAttached, attached)
	st.data = &Data{Incident: doc}
	st.humanf("attached incident %s %s -> %s (%s)\n",
		row.Bundle, row.Sha[:shortShaLen], st.incidentDisplay(), pathCount(len(row.Paths)))
	return nil
}

func (in *incidentInput) row() *incident.Row {
	return &incident.Row{
		SchemaVersion: incident.Version,
		Bundle:        in.bundle,
		Sha:           in.sha,
		Paths:         in.paths,
		Note:          in.note,
		URL:           in.url,
		DetectedAt:    in.at,
	}
}

func (st *state) attachIncident(row *incident.Row) (*incident.Row, string, *core.RefusalError) {
	if st.req.DryRun {
		return st.previewAttach(row)
	}
	kept, appended, err := st.writeIncident(row)
	if err != nil {
		return nil, "", err
	}
	return kept, attachedText(appended), nil
}

func (st *state) writeIncident(row *incident.Row) (*incident.Row, bool, *core.RefusalError) {
	if ref := st.ensureStateIgnore(); ref != nil {
		return nil, false, ref
	}
	kept, appended, err := incident.Upsert(st.root, row)
	if err != nil {
		return nil, false, st.incidentRefusal(err)
	}
	return kept, appended, nil
}

func (st *state) ensureStateIgnore() *core.RefusalError {
	serr := config.NewLayout(st.root).EnsureStateIgnore()
	if serr == nil {
		return nil
	}
	if ref := config.RefusalOf(serr); ref != nil {
		return ref
	}
	return st.refuse(codeLearnFailed, fmt.Sprintf(msgWriteIgnore, st.root, serr))
}

func (st *state) incidentRefusal(err error) *core.RefusalError {
	switch {
	case errors.Is(err, incident.ErrBusy):
		return st.refuse(codeStoreBusy, fmt.Sprintf(msgBusyIncident, st.incidentDisplay()))
	case errors.Is(err, incident.ErrTooLarge):
		return st.refuse(codeLedgerTooLarge, fmt.Sprintf(msgFullIncident, st.incidentDisplay(), jq.MaxKBBytes))
	case errors.Is(err, incident.ErrCorrupt):
		return st.corruptIncident()
	default:
		return st.refuse(codeLearnFailed, fmt.Sprintf(msgWriteIncident, st.incidentDisplay(), err))
	}
}

func (st *state) previewAttach(row *incident.Row) (*incident.Row, string, *core.RefusalError) {
	kept, appended, err := incident.Plan(st.root, row)
	if err != nil {
		return nil, "", st.incidentRefusal(err)
	}
	return kept, attachedText(appended), nil
}

func (st *state) corruptIncident() *core.RefusalError {
	return st.refuse(codeCorruptStore, fmt.Sprintf(msgCorruptIncident, st.incidentDisplay()))
}

func (st *state) incidentDisplay() string {
	return filepath.ToSlash(filepath.Join(st.root, incident.File))
}

func (st *state) validateIncident() (*incidentInput, *core.RefusalError) {
	dir, ref := st.incidentBundleDir()
	if ref != nil {
		return nil, ref
	}
	sha, ref := st.incidentSha()
	if ref != nil {
		return nil, ref
	}
	paths, ref := st.incidentPaths()
	if ref != nil {
		return nil, ref
	}
	in := &incidentInput{bundle: filepath.Base(dir), sha: sha, paths: paths, at: st.now}
	in.note, ref = st.incidentNote()
	if ref != nil {
		return nil, ref
	}
	in.url, ref = st.incidentURL()
	if ref != nil {
		return nil, ref
	}
	if ref := st.applyIncidentAt(in); ref != nil {
		return nil, ref
	}
	return in, nil
}

func (st *state) incidentBundleDir() (string, *core.RefusalError) {
	dir, ref := readcommon.ResolveBundleDir(st.root, st.req.Incident)
	if ref != nil {
		return "", st.refuse(codeBadFlags, fmt.Sprintf(msgIncidentBadName, st.req.Incident))
	}
	if !readcommon.IsDir(dir) {
		return "", st.refuse(codeMissingBundle, fmt.Sprintf(msgIncidentMissing, dir))
	}
	if !readcommon.IsFile(dir + "/findings.json") {
		return "", st.refuse(codeMissingFindings, fmt.Sprintf(msgIncidentFindings, dir))
	}
	return dir, nil
}

func (st *state) incidentSha() (string, *core.RefusalError) {
	sha := st.req.Sha
	if !incident.ValidSha(sha) {
		return "", st.refuse(codeBadFlags, fmt.Sprintf(msgIncidentSha, sha))
	}
	return sha, nil
}

func (st *state) incidentPaths() ([]string, *core.RefusalError) {
	if len(st.req.Paths) == 0 {
		return nil, st.refuse(codeBadFlags, msgIncidentPaths)
	}
	seen := map[string]bool{}
	paths := make([]string, 0, len(st.req.Paths))
	for _, p := range st.req.Paths {
		if !validLearningPath(p) {
			return nil, &core.RefusalError{Code: codeBadScope, Message: msgLearningScope}
		}
		if !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	return paths, nil
}

func (st *state) incidentNote() (*string, *core.RefusalError) {
	note := strings.TrimSpace(stripControls(st.req.Note))
	if note == "" {
		return nil, nil
	}
	if len(note) > incidentNoteMaxBytes {
		return nil, st.refuse(codeBadFlags, fmt.Sprintf(msgIncidentNote, incidentNoteMaxBytes))
	}
	return &note, nil
}

func (st *state) incidentURL() (*string, *core.RefusalError) {
	raw := strings.TrimSpace(st.req.URL)
	if raw == "" {
		return nil, nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, st.refuse(codeBadFlags, msgIncidentURL)
	}
	return &raw, nil
}

func (st *state) applyIncidentAt(in *incidentInput) *core.RefusalError {
	raw := strings.TrimSpace(st.req.At)
	if raw == "" {
		return nil
	}
	at, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return st.refuse(codeBadAt, fmt.Sprintf(msgIncidentAt, raw))
	}
	in.at = at.UTC().Format(time.RFC3339)
	return nil
}

func stripControls(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

func attachedText(appended bool) string {
	if appended {
		return "appended"
	}
	return "existing"
}

func pathCount(n int) string {
	if n == 1 {
		return "1 path"
	}
	return fmt.Sprintf("%d paths", n)
}
