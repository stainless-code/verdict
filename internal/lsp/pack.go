package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	skillfs "github.com/stainless-code/verdict"
	"github.com/stainless-code/verdict/internal/core"
	packcore "github.com/stainless-code/verdict/internal/core/pack"
	"github.com/stainless-code/verdict/internal/packtest"
	"github.com/stainless-code/verdict/internal/schemacheck"
)

const (
	sourcePack     = "verdict pack"
	sourcePackTest = "verdict pack test"
	packSchema     = "schemas/pack.schema.json"
	// installedPacks is where a repository keeps its own packs.
	installedPacks = "/.verdict/packs/"
	// maxPackDiagnostics bounds what one manifest contributes.
	maxPackDiagnostics = 50
	// maxJSONDepth bounds the walk that places a violation on its line.
	maxJSONDepth = 32

	codePackSchema = "schema"
	codeUnsafePack = "pack-unsafe-path"
	additional     = "additional properties not allowed: "
)

// packRun is one pack's last test results by file key, and the root it ran in.
type packRun struct {
	files map[string]packFile
	root  string
}

// packFile is one file's pack diagnostics, under the URI they publish as.
type packFile struct {
	uri   string
	diags []Diagnostic
}

// publishedPackSchema is the embedded schemas/pack.schema.json.
func publishedPackSchema() (any, error) {
	raw, err := skillfs.Read(packSchema)
	if err != nil {
		return nil, &ioError{op: "read pack schema", err: err}
	}
	schema, err := schemacheck.Decode(raw)
	if err != nil {
		return nil, &ioError{op: "decode pack schema", err: err}
	}
	return schema, nil
}

// checkManifest validates one buffer against the published pack schema when it
// is a pack manifest, and forgets it when it is not. The caller holds stateMu.
func (s *Server) checkManifest(key, uri, text string) {
	var diags []Diagnostic
	if _, p, err := absFromURI(uri, s.windows); err == nil && isManifest(p, text) {
		diags = schemaDiagnostics(text)
	}
	if len(diags) == 0 {
		delete(s.manifests, key)
		return
	}
	s.manifests[key] = packFile{uri: uri, diags: diags}
}

// recheckManifest validates the saved buffer again. The caller holds stateMu.
func (s *Server) recheckManifest(key, uri string) {
	doc := s.docs[key]
	if doc == nil {
		return
	}
	if b := doc.bufs[uri]; b != nil && b.hasText {
		s.checkManifest(key, uri, b.text)
	}
}

// isManifest reports a lens pack manifest: a pack.json under .verdict/packs,
// or one that reads like a manifest. Other tools name files pack.json too.
func isManifest(p, text string) bool {
	if path.Base(p) != packcore.ManifestFile {
		return false
	}
	if strings.Contains(p, installedPacks) {
		return true
	}
	// The first value decides: bytes after it are the schema check's to report.
	var keys map[string]json.RawMessage
	if json.NewDecoder(strings.NewReader(text)).Decode(&keys) != nil {
		return false
	}
	has := func(name string) bool { _, ok := keys[name]; return ok }
	return (has("lenses") || has("rules")) && (has("schema_version") || has("name"))
}

// schemaDiagnostics are the published schema's violations, each on the line of
// the value that broke it. The schema is the embedded copy: nothing is fetched.
func schemaDiagnostics(text string) []Diagnostic {
	lines := strings.Split(text, "\n")
	at := func(line int, code, message string) Diagnostic {
		line = min(max(line, 0), len(lines)-1)
		return Diagnostic{
			Range: lspRange{
				Start: position{Line: line},
				End:   position{Line: line, Character: utf16Len(strings.TrimSuffix(lines[line], "\r"))},
			},
			Severity: severityError,
			Code:     code,
			Source:   sourcePack,
			Message:  plainLine(message),
		}
	}
	if len(text) > packcore.MaxFileBytes {
		return []Diagnostic{at(0, packcore.CodePackTooLarge, "pack.json is over the pack file cap")}
	}
	value, err := schemacheck.Decode([]byte(text))
	if err != nil {
		return []Diagnostic{at(syntaxLine(text), codePackSchema, "not one JSON value")}
	}
	schema, err := publishedPackSchema()
	if err != nil {
		return []Diagnostic{at(0, codePackSchema, err.Error())}
	}
	violations := schemacheck.Validate(schema, schema, value)
	placed := jsonLines(text)
	out := make([]Diagnostic, 0, min(len(violations), maxPackDiagnostics))
	for _, v := range violations[:min(len(violations), maxPackDiagnostics)] {
		out = append(out, at(lineOf(placed, v), codePackSchema, v.String()))
	}
	return out
}

// syntaxLine is the 0-based line a JSON syntax error is on.
func syntaxLine(text string) int {
	var value any
	err := json.Unmarshal([]byte(text), &value)
	if syntax, ok := errors.AsType[*json.SyntaxError](err); ok {
		return strings.Count(text[:min(int(syntax.Offset), len(text))], "\n")
	}
	return 0
}

// lineOf places a violation: the unknown key it names, else its value.
func lineOf(placed map[string]int, v schemacheck.Violation) int {
	if names, ok := strings.CutPrefix(v.Msg, additional); ok {
		first, _, _ := strings.Cut(names, " ")
		if line, ok := placed[v.Path+"."+first]; ok {
			return line
		}
	}
	return placed[v.Path]
}

// jsonLines maps each JSON path schemacheck spells to its 0-based line.
func jsonLines(text string) map[string]int {
	w := &jsonWalk{text: text, dec: json.NewDecoder(strings.NewReader(text)), placed: map[string]int{}}
	w.dec.UseNumber()
	w.value("$", 0)
	return w.placed
}

type jsonWalk struct {
	dec    *json.Decoder
	placed map[string]int
	text   string
	offset int
	line   int
}

// here is the line of the last token read: a JSON token never spans lines.
func (w *jsonWalk) here() int {
	next := int(w.dec.InputOffset())
	w.line += strings.Count(w.text[w.offset:next], "\n")
	w.offset = next
	return w.line
}

func (w *jsonWalk) value(at string, depth int) bool {
	token, err := w.dec.Token()
	if err != nil || depth > maxJSONDepth {
		return false
	}
	if _, seen := w.placed[at]; !seen {
		w.placed[at] = w.here()
	}
	switch token {
	case json.Delim('{'):
		return w.members(at, depth)
	case json.Delim('['):
		return w.elements(at, depth)
	}
	return true
}

func (w *jsonWalk) elements(at string, depth int) bool {
	for i := 0; w.dec.More(); i++ {
		if !w.value(at+"["+strconv.Itoa(i)+"]", depth+1) {
			return false
		}
	}
	_, err := w.dec.Token()
	return err == nil
}

func (w *jsonWalk) members(at string, depth int) bool {
	for w.dec.More() {
		token, err := w.dec.Token()
		name, ok := token.(string)
		if err != nil || !ok {
			return false
		}
		child := at + "." + name
		w.placed[child] = w.here()
		if !w.value(child, depth+1) {
			return false
		}
	}
	_, err := w.dec.Token()
	return err == nil
}

// packDiagnostics is what pack validation and the last test runs say about one
// file. The caller holds stateMu.
func (s *Server) packDiagnostics(key string) []Diagnostic {
	out := slices.Clone(s.manifests[key].diags)
	for _, dir := range slices.Sorted(maps.Keys(s.packRuns)) {
		out = append(out, s.packRuns[dir].files[key].diags...)
	}
	return out
}

// packTargets adds every file with pack diagnostics to a republish.
func (s *Server) packTargets(targets map[string]string) {
	for key, file := range s.manifests {
		targets[key] = file.uri
	}
	for _, run := range s.packRuns {
		for key, file := range run.files {
			targets[key] = file.uri
		}
	}
}

// refilePacks keeps, after the roots changed, the pack diagnostics a served
// root still holds. The caller holds stateMu.
func (s *Server) refilePacks() {
	manifests := s.manifests
	s.manifests = map[string]packFile{}
	for _, file := range manifests {
		doc := s.docs[s.uriKeys[file.uri]]
		if doc == nil {
			continue
		}
		if ref, ok := s.refFor(file.uri, doc.physical); ok && len(ref.roots) > 0 {
			s.manifests[ref.key] = file
		}
	}
	maps.DeleteFunc(s.packRuns, func(_ string, run packRun) bool { return !s.serves(run.root) })
}

// packTarget is the pack a command names, confined to a served root.
type packTarget struct {
	// dir is the pack directory's physical OS path; rel its slash path under
	// root.
	dir  string
	rel  string
	root servedRoot
}

// fileAt is the key and URI of one file of the pack; a name that cannot be
// spelled under the root reads as the manifest.
func (p *packTarget) fileAt(name string) (string, string) {
	rel := path.Join(p.rel, name)
	if name == "" || confineRel(rel) != nil {
		rel = path.Join(p.rel, packcore.ManifestFile)
	}
	return p.root.fileKey(rel), p.root.uriFor(rel)
}

// packArgument names a pack by its manifest.
type packArgument struct {
	URI string `json:"uri"`
}

// handlePackTest runs a pack's eval cases offline, as `verdict pack test --dir`
// does, and publishes what failed or was skipped on the pack's files. It runs
// nothing from the pack and writes nothing.
func (s *Server) handlePackTest(ctx context.Context, msg *rpcMessage, params *executeCommandParams) {
	var arg packArgument
	detail, ok := decodeArgument(params.Arguments, &arg)
	if !ok || arg.URI == "" {
		s.refuseParams(msg.ID, params.Command+` takes one argument {"uri"}, the pack.json to test`+detail)
		return
	}
	target, ref := s.packAt(arg.URI)
	if ref != nil {
		s.refuse(msg.ID, ref)
		return
	}
	at := core.NowUTC(s.cfg.Now())
	resp, ref := testPack(ctx, target.dir, at)
	if ctx.Err() != nil {
		s.writeError(msg.ID, rpcRequestCancelled, "request canceled", nil)
		return
	}
	if ref != nil {
		s.publishPackRun(target, []packFinding{{severity: severityError, code: ref.Code, message: ref.Message}})
		s.refuse(msg.ID, ref)
		return
	}
	s.publishPackRun(target, packFindings(resp.Data))
	summary := resp.Data.Summary
	kind := msgInfo
	if summary.Fail > 0 {
		kind = msgWarning
	}
	s.showMessage(kind, "verdict: "+plainLine(resp.Data.Pack)+": "+strconv.Itoa(summary.Pass)+" pass, "+
		strconv.Itoa(summary.Skip)+" skip, "+strconv.Itoa(summary.Fail)+" fail")
	s.writeEnvelope(msg.ID, core.RenderEnvelope(verbName, "", "", resp.At, resp.Next, nil, core.Wire(resp.Data), nil))
}

// packAt resolves a pack.json URI to its directory. Both the file and the
// directory it really lives in must be inside a served root.
func (s *Server) packAt(uri string) (*packTarget, *core.RefusalError) {
	outside := &core.RefusalError{
		Code:    codeUnsafePack,
		Message: core.Msgf("lsp: %s is not a pack.json inside a served root", quote(uri)),
	}
	_, p, err := absFromURI(uri, s.windows)
	if err != nil || path.Base(p) != packcore.ManifestFile {
		return nil, outside
	}
	physical := s.physicalOfURI(uri)
	if physical == "" || path.Base(physical) != packcore.ManifestFile {
		return nil, outside
	}
	if target, ok := s.packUnderRoot(uri, physical); ok {
		return target, nil
	}
	return nil, outside
}

// packUnderRoot is the pack in the served root that really holds the manifest.
func (s *Server) packUnderRoot(uri, physical string) (*packTarget, bool) {
	s.stateMu.Lock()
	roots := s.rootsSnapshot()
	s.stateMu.Unlock()
	for i := range roots {
		rel, err := roots[i].relFromPhysical(physical)
		if err != nil {
			continue
		}
		if spelled, err := roots[i].relFromURI(uri); err == nil {
			rel = spelled
		}
		return &packTarget{
			root: roots[i], rel: path.Dir(rel), dir: filepath.Dir(filepath.FromSlash(physical)),
		}, true
	}
	return nil, false
}

func testPack(ctx context.Context, dir, at string) (*packtest.TestResponse, *core.RefusalError) {
	p, set, ref := packcore.ResolveDir(dir)
	if ref != nil {
		return nil, ref
	}
	return packtest.Run(ctx, p, set, at)
}

// packFinding is one problem a test run found; file is pack-relative.
type packFinding struct {
	file     string
	code     string
	message  string
	severity int
}

func packFindings(data *packtest.TestData) []packFinding {
	var out []packFinding
	for _, c := range data.Cases {
		severity := severityError
		switch c.Status {
		case "FAIL":
		case "SKIP":
			severity = severityWarning
		default:
			continue
		}
		out = append(out, packFinding{
			file: c.File, code: c.Case, severity: severity,
			message: c.Status + " " + c.Case + ": " + c.Reason,
		})
	}
	return out
}

// publishPackRun replaces one pack's test diagnostics and republishes.
func (s *Server) publishPackRun(target *packTarget, found []packFinding) {
	files := map[string]packFile{}
	for _, f := range found {
		key, uri := target.fileAt(f.file)
		file := files[key]
		file.uri = uri
		file.diags = append(file.diags, Diagnostic{
			Range:    lspRange{End: position{Line: 1}},
			Severity: f.severity,
			Code:     plainLine(f.code),
			Source:   sourcePackTest,
			Message:  plainLine(strings.Join(strings.Fields(f.message), " ")),
		})
		files[key] = file
	}
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if !s.serves(target.root.ID) {
		return // the folder left while the test ran
	}
	id := target.root.fileKey(path.Join(target.rel, packcore.ManifestFile))
	if len(files) == 0 {
		delete(s.packRuns, id)
	} else {
		s.packRuns[id] = packRun{files: files, root: target.root.ID}
	}
	s.republishAll()
}

// packAction offers to test the pack whose manifest is the open document.
func (s *Server) packAction(uri string) (codeAction, bool) {
	_, p, err := absFromURI(uri, s.windows)
	if err != nil || path.Base(p) != packcore.ManifestFile {
		return codeAction{}, false
	}
	s.stateMu.Lock()
	doc := s.docs[s.uriKeys[uri]]
	text := ""
	if doc != nil && doc.bufs[uri] != nil {
		text = doc.bufs[uri].text
	}
	s.stateMu.Unlock()
	if !isManifest(p, text) {
		return codeAction{}, false
	}
	const title = "verdict: test this lens pack"
	return codeAction{
		Title:       title,
		Kind:        kindQuickFix,
		Diagnostics: []Diagnostic{},
		Command:     command{Title: title, Command: CommandPackTest, Arguments: []actionArgument{{URI: uri}}},
	}, true
}
