package extensioncore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

// Conformance is the kit's result for one extension.
type Conformance struct {
	Name            string       `json:"name"`
	Kind            string       `json:"kind"`
	ProtocolVersion string       `json:"protocol_version"`
	SHA256          string       `json:"sha256"`
	Cases           []CaseResult `json:"cases"`
	Passed          bool         `json:"passed"`
}

// CaseResult is one conformance case.
type CaseResult struct {
	ID    string `json:"id"`
	About string `json:"about"`
	// Detail says why a failed case failed.
	Detail string `json:"detail,omitempty"`
	Passed bool   `json:"passed"`
}

// The probes of the cases that must be refused.
const (
	offeredUnknownVersion = "0-verdict-conformance"
	unknownMethod         = "verdict-conformance-unknown"
	absentFile            = "verdict-conformance-absent.go"
	futureField           = "verdict_conformance_future"
)

// conformanceCase is one case: the content the program sees, what it is sent,
// and what its answer must be.
type conformanceCase struct {
	files map[string]string
	// input builds verdict's messages; nil sends the ordinary two.
	input func(l *launch, changed []Changed) ([]byte, error)
	// judge reads the program's output and how its run ended, and returns why
	// the case failed, "" when it passed.
	judge   func(h *Host, l *launch, changed []Changed, output []byte, ran error) string
	id      string
	about   string
	changed []Changed
}

const goSource = "package sample\n\nfunc Sample() int {\n\treturn 1\n}\n"

const (
	sampleMode = 0o600
	// sampleFirst and sampleLast are the lines of goSource's function.
	sampleFirst, sampleLast = 3, 5
)

func conformanceCases() []conformanceCase {
	one := map[string]string{"sample.go": goSource, "web/sample.ts": "export const sample = 1;\n"}
	changedOne := []Changed{
		{Path: "sample.go", Ranges: [][2]int{{sampleFirst, sampleLast}}},
		{Path: "web/sample.ts", Ranges: [][2]int{{1, 1}}},
	}
	awkward := map[string]string{"-rf.go": goSource, "a b.go": goSource, "ünï.go": goSource}
	var awkwardChanged []Changed
	for _, name := range slices.Sorted(maps.Keys(awkward)) {
		awkwardChanged = append(awkwardChanged, Changed{Path: name, Ranges: [][2]int{{1, 1}}})
	}
	return []conformanceCase{
		{
			id: "scan", about: "answers an ordinary scan with a valid result", files: one, changed: changedOne,
			judge: validReply,
		},
		{
			id: "no-changes", about: "answers a scan with no changed file", files: one, changed: []Changed{},
			judge: validReply,
		},
		{
			id: "awkward-names", about: "reads files whose names look like flags or hold spaces", files: awkward,
			changed: awkwardChanged, judge: validReply,
		},
		{
			id: "later-fields", about: "ignores fields it does not know in verdict's messages", files: one,
			changed: changedOne, input: laterFields, judge: validReply,
		},
		{
			id: "absent-file", about: "reports incomplete when a changed file is not in the view", files: one,
			changed: []Changed{{Path: absentFile, Ranges: [][2]int{{1, 1}}}}, judge: saysIncomplete,
		},
		{
			id: "unknown-version", about: "answers unsupported-protocol to a version it does not speak", files: one,
			changed: changedOne, input: unknownVersion, judge: refusesVersion,
		},
		{
			id: "unknown-method", about: "answers an error to a method it does not offer", files: one,
			changed: changedOne, input: otherMethod, judge: refusesMethod,
		},
		{
			id: "no-request", about: "reports no result, and does not crash, when no request follows the hello", files: one,
			changed: changedOne, input: helloOnly, judge: noResult,
		},
	}
}

// Conform runs the kit over one extension. A failure to run it at all — an
// unpinned program, no sandbox — is returned as its own refusal; how the
// program behaves is the result.
func (h *Host) Conform(ctx context.Context, ext *config.PersonalExtension) (*Conformance, error) {
	if err := h.Check(ext); err != nil {
		return nil, err
	}
	out := &Conformance{
		Name: ext.Name, Kind: ext.Kind, ProtocolVersion: ProtocolVersion, SHA256: ext.SHA256,
		Cases: []CaseResult{}, Passed: true,
	}
	for _, c := range conformanceCases() {
		detail, err := h.conformOne(ctx, ext, &c)
		if err != nil {
			return nil, err
		}
		out.Cases = append(out.Cases, CaseResult{ID: c.id, About: c.about, Detail: detail, Passed: detail == ""})
		out.Passed = out.Passed && detail == ""
	}
	return out, nil
}

func (h *Host) conformOne(ctx context.Context, ext *config.PersonalExtension, c *conformanceCase) (string, error) {
	l, done, err := h.start(ctx, ext, Content{Changed: c.changed, Fill: fillWith(c.files)})
	if err != nil {
		return "", err
	}
	defer done()
	build := c.input
	if build == nil {
		build = h.request
	}
	input, err := build(l, c.changed)
	if err != nil {
		return "", refuseExtensionf(codeFailed, ext.Name, "%v", err)
	}
	output, ran := h.execute(ctx, l, input)
	return h.grade(c, l, output, ran)
}

// grade is why a case failed, "" when it passed. A run that never happened is
// the kit's own failure.
func (h *Host) grade(c *conformanceCase, l *launch, output []byte, ran error) (string, error) {
	if ran != nil {
		ref, ok := errors.AsType[*core.RefusalError](ran)
		if !ok || ref.Code == codeSandbox {
			return "", ran
		}
		if ref.Code == codeLimit {
			return ref.Message, nil
		}
	}
	// A reason may quote what the program printed.
	return h.redact(c.judge(h, l, c.changed, output, ran)), nil
}

func fillWith(files map[string]string) func(context.Context, string) ([]string, error) {
	return func(_ context.Context, view string) ([]string, error) {
		names := slices.Sorted(maps.Keys(files))
		for _, name := range names {
			if err := writeSample(filepath.Join(view, filepath.FromSlash(name)), files[name]); err != nil {
				return nil, jq.Sealed("write the sample content", err)
			}
		}
		return names, nil
	}
}

func writeSample(path, body string) error {
	if err := storepath.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		return jq.Sealed("make its directory", err)
	}
	if err := os.WriteFile(path, []byte(body), sampleMode); err != nil {
		return jq.Sealed("write it", err)
	}
	return nil
}

func validReply(h *Host, l *launch, changed []Changed, output []byte, ran error) string {
	if ran != nil {
		return ran.Error()
	}
	if _, err := h.read(l, output, changed); err != nil {
		return err.Error()
	}
	return ""
}

func saysIncomplete(h *Host, l *launch, changed []Changed, output []byte, ran error) string {
	if detail := validReply(h, l, changed, output, ran); detail != "" {
		return detail
	}
	if parsed, bad := parseReply(output, l.ext.Kind, l.ext.Name); bad == nil && parsed.status != StatusIncomplete {
		return core.Msgf("the program reported %q for a file it could not have read", parsed.status)
	}
	return ""
}

func chomp(line []byte) []byte { return bytes.TrimSuffix(line, []byte{'\n'}) }

// replyTypes are the types of the output's lines, "" for one that is not a
// JSON object.
func replyTypes(output []byte) []string {
	var out []string
	for line := range bytes.Lines(output) {
		obj, bad := object(chomp(line), 1)
		kind := ""
		if bad == nil {
			kind, _ = obj[keyType].(string) //nolint:errcheck // a non-string type is no type
		}
		out = append(out, kind)
	}
	return out
}

// errorFrame holds a line to the whole shape of an error, by the reading a
// scan gives it.
func errorFrame(line []byte) (map[string]any, *outputError) {
	obj, bad := object(line, 1)
	if bad != nil {
		return nil, bad
	}
	if obj[keyType] != typeError {
		return nil, badOutput("the line is not an error")
	}
	if bad := programError(obj, true); bad.Code == codeBadOutput {
		return nil, bad
	}
	return obj, nil
}

func refusesVersion(_ *Host, _ *launch, _ []Changed, output []byte, _ error) string {
	obj, bad := errorFrame(chomp(output))
	if bad != nil || obj[keyCode] != unsupportedProtocol {
		return `want one line {"type":"error","code":"` + unsupportedProtocol + `","message":…}`
	}
	return ""
}

func refusesMethod(_ *Host, l *launch, _ []Changed, output []byte, _ error) string {
	want := "want the hello, then an error with a code and a message"
	if !slices.Equal(replyTypes(output), []string{typeHello, typeError}) {
		return want
	}
	first, rest, _ := bytes.Cut(output, []byte{'\n'})
	if _, bad := errorFrame(chomp(rest)); bad != nil {
		return want
	}
	obj, bad := object(first, 1)
	if bad != nil {
		return want
	}
	if _, bad := parseHello(obj, l.ext.Kind, l.ext.Name); bad != nil {
		return bad.reason
	}
	return ""
}

// noResult accepts a program that ends cleanly having reported nothing, or
// fails and says why in an error. One that fails without a word crashed.
func noResult(_ *Host, _ *launch, _ []Changed, output []byte, ran error) string {
	if slices.Contains(replyTypes(output), typeResult) {
		return "the program reported a result for a request it never got"
	}
	if ran == nil {
		return ""
	}
	lines := bytes.Split(chomp(output), []byte{'\n'})
	if _, bad := errorFrame(lines[len(lines)-1]); bad != nil {
		return "the program failed without an error saying why: " + ran.Error()
	}
	return ""
}

func unknownVersion(l *launch, changed []Changed) ([]byte, error) {
	hello, request := l.messages(changed)
	hello.ProtocolVersions = []string{offeredUnknownVersion}
	return requestLines(hello, request)
}

func otherMethod(l *launch, changed []Changed) ([]byte, error) {
	hello, request := l.messages(changed)
	request.Method = unknownMethod
	return requestLines(hello, request)
}

func helloOnly(l *launch, changed []Changed) ([]byte, error) {
	hello, _ := l.messages(changed)
	return jsonLines(hello)
}

// laterFields adds a field to each message, as a later revision of this
// protocol version may.
func laterFields(l *launch, changed []Changed) ([]byte, error) {
	hello, request := l.messages(changed)
	var messages []any
	for _, message := range []any{hello, request} {
		raw, err := jq.Marshal(message)
		if err != nil {
			return nil, jq.Sealed("encode the extension request", err)
		}
		fields := map[string]any{}
		if err := json.Unmarshal(raw, &fields); err != nil {
			return nil, jq.Sealed("encode the extension request", err)
		}
		fields[futureField] = true
		if params, ok := fields["params"].(map[string]any); ok {
			params[futureField] = true
		}
		messages = append(messages, fields)
	}
	return jsonLines(messages...)
}

// Refusal is the refusal of an extension that failed the kit, nil when it
// passed.
func (c *Conformance) Refusal() *core.RefusalError {
	if c.Passed {
		return nil
	}
	var failed []string
	for _, result := range c.Cases {
		if !result.Passed {
			failed = append(failed, result.ID)
		}
	}
	return refuseExtensionf(codeNonconformant, c.Name, "failed %d of %d conformance cases: %s",
		len(failed), len(c.Cases), failed)
}
