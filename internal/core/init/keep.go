package initcore

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/kb"
	"github.com/stainless-code/verdict/internal/untrusted"
)

const statusAdd = "add"

// control is one planned .verdict file. body is the whole file after the run,
// added what a file that exists gains, lost the lines a replacement drops.
type control struct {
	name, status, body string
	tail               string
	added, lost        []string
}

// controlsFor plans the .verdict files. A --ci run is about the CI file: it
// writes the others only for a team that has neither settings nor rules yet,
// and never reads, extends or replaces one that is there.
func (st *state) controlsFor(vals presetVals) ([]control, *core.RefusalError) {
	if st.ci == nil {
		return st.planControls(vals)
	}
	if st.exists(configName) || st.exists(rulesName) {
		return nil, nil
	}
	var planned []control
	for _, name := range targets {
		if !st.exists(name) {
			planned = append(planned, control{name: name, status: statusCreate, body: st.starter(name, vals)})
		}
	}
	return planned, nil
}

func (st *state) exists(name string) bool {
	_, err := os.Lstat(st.reviewPath(name))
	return !errors.Is(err, fs.ErrNotExist)
}

func (st *state) starter(name string, vals presetVals) string {
	body := presetFiles(vals, st.share...)[name]
	if name != configName {
		body += newlineStr
	}
	return body
}

func (st *state) planControls(vals presetVals) ([]control, *core.RefusalError) {
	planned := make([]control, 0, len(targets))
	for _, name := range targets {
		c, ref := st.planControl(name, st.starter(name, vals), vals)
		if ref != nil {
			return nil, ref
		}
		planned = append(planned, c)
	}
	return planned, nil
}

func (st *state) planControl(name, starter string, vals presetVals) (control, *core.RefusalError) {
	if info, err := os.Lstat(st.reviewPath(name)); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		st.warn(".verdict/" + name + " is a link, so init leaves it alone; change the file it leads to")
		return control{name: name, status: statusKeep}, nil
	}
	cur, err := os.ReadFile(st.reviewPath(name))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return control{name: name, status: statusCreate, body: starter}, nil
	case err != nil:
		return control{}, st.refuse(codeInitFailed, "init cannot read .verdict/"+name+", so it writes nothing")
	case strings.TrimSuffix(string(cur), newlineStr) == strings.TrimSuffix(starter, newlineStr):
		return control{name: name, status: statusKeep, body: string(cur)}, nil
	case st.req.Force:
		return control{name: name, status: statusOverwrite, body: starter, lost: lostLines(cur, []byte(starter))}, nil
	}
	return st.planAdd(name, cur, vals)
}

func (st *state) planAdd(name string, cur []byte, vals presetVals) (control, *core.RefusalError) {
	var out control
	var err error
	switch name {
	case configName:
		out, err = addSettings(cur, vals)
	case rulesName:
		out, err = addRules(cur)
	default:
		out = addIgnores(cur)
	}
	if err != nil {
		return control{}, st.refuse(codeBadConfig, fmt.Sprintf(
			".verdict/%s is not valid, and init changed nothing: %v. Repair that file (a newer verdict may have written it: "+
				"verdict upgrade), or move it away and run verdict init --yes again, "+
				"which writes a new one and only adds what the others lack",
			name, err))
	}
	out.name, out.status = name, statusAdd
	if len(out.added) == 0 {
		out.status = statusKeep
	}
	return out, nil
}

func addIgnores(cur []byte) control {
	have := strings.Split(strings.ReplaceAll(string(cur), "\r\n", newlineStr), newlineStr)
	var missing []string
	for line := range strings.SplitSeq(gitignoreBody, newlineStr) {
		if !slices.Contains(have, line) {
			missing = append(missing, line)
		}
	}
	return appended(cur, missing, missing)
}

func addRules(cur []byte) (control, error) {
	rows, err := kb.ParseRows(cur)
	if err != nil {
		return control{}, err //nolint:wrapcheck // the refusal names the file, the store error the line
	}
	var ids, lines []string
	for line := range strings.SplitSeq(kbStarter(), newlineStr) {
		starter, err := kb.ParseRows([]byte(line))
		if err != nil {
			return control{}, err //nolint:wrapcheck // the starter is a constant of this package
		}
		id, _ := starter[0].Get("id")
		if kb.FindRow(rows, jq.StrOf(id)) == nil {
			ids, lines = append(ids, jq.StrOf(id)), append(lines, line)
		}
	}
	return appended(cur, lines, ids), nil
}

func appended(cur []byte, lines, names []string) control {
	if len(lines) == 0 {
		return control{body: string(cur)}
	}
	tail := strings.Join(lines, newlineStr) + newlineStr
	if len(cur) > 0 && !bytes.HasSuffix(cur, []byte(newlineStr)) {
		tail = newlineStr + tail
	}
	return control{body: string(cur) + tail, tail: tail, added: names}
}

const (
	keyDefaults = "defaults"
	keyKBPolicy = "kb_policy"
)

type setting struct{ key, text string }

// addSettings adds the preset's settings the file does not have, between the
// team's own bytes instead of rendering the file again. A missing verify.share
// stays missing: a team that wants every snapshot clean deletes it.
func addSettings(cur []byte, vals presetVals) (control, error) {
	if _, ref := config.Parse(cur); ref != nil {
		return control{}, ref //nolint:wrapcheck // the refusal names the file
	}
	out := control{body: string(cur)}
	root := members(cur)
	defaults := members(root[keyDefaults])
	if _, ok := root[keyDefaults]; !ok {
		return out, addAt(&out, nil, []setting{{keyDefaults, presetDefaults(vals)}})
	}
	if defaults == nil {
		return out, nil
	}
	if policy := members(defaults[keyKBPolicy]); policy != nil {
		if err := addAt(&out, []string{keyDefaults, keyKBPolicy}, missingSettings(policy, policySettings(vals))); err != nil {
			return control{}, err
		}
	}
	err := addAt(&out, []string{keyDefaults}, missingSettings(defaults, defaultSettings(vals)))
	return out, err
}

// members reads an object's keys, nil when raw is no object.
func members(raw []byte) map[string]json.RawMessage {
	var out map[string]json.RawMessage
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

func missingSettings(have map[string]json.RawMessage, want []setting) []setting {
	return slices.DeleteFunc(want, func(s setting) bool { _, ok := have[s.key]; return ok })
}

func addAt(c *control, path []string, missing []setting) error {
	if len(missing) == 0 {
		return nil
	}
	scan := jsonScan{dec: json.NewDecoder(strings.NewReader(c.body))}
	end, empty := scan.objectEnd(path)
	if scan.err != nil {
		return scan.err
	}
	indent := strings.Repeat("  ", len(path)+1)
	texts := make([]string, 0, len(missing))
	for _, s := range missing {
		texts = append(texts, indent+`"`+s.key+`": `+s.text)
		c.added = append(c.added, strings.Join(append(slices.Clone(path), s.key), "."))
	}
	text := newlineStr + strings.Join(texts, ","+newlineStr) + newlineStr + indent[2:]
	if !empty {
		text = "," + text
	}
	c.tail += strings.Join(texts, newlineStr) + newlineStr
	c.body = strings.TrimRight(c.body[:end], " \t\r\n") + text + c.body[end:]
	return nil
}

// jsonScan walks one document and keeps its first error.
type jsonScan struct {
	dec *json.Decoder
	err error
}

func (s *jsonScan) token() json.Token {
	if s.err != nil {
		return nil
	}
	tok, err := s.dec.Token()
	s.err = err
	return tok
}

// objectEnd finds the closing brace of the object at path.
func (s *jsonScan) objectEnd(path []string) (end int, empty bool) {
	s.token()
	empty = true
	for s.err == nil && s.dec.More() {
		empty = false
		if key := s.token(); len(path) > 0 && key == path[0] {
			return s.objectEnd(path[1:])
		}
		var skipped json.RawMessage
		s.err = s.dec.Decode(&skipped)
	}
	s.token()
	return int(s.dec.InputOffset()) - 1, empty
}

// lostLines are the lines of cur that next no longer has.
func lostLines(cur, next []byte) []string {
	left := make(map[string]int)
	for line := range strings.SplitSeq(string(next), newlineStr) {
		left[line]++
	}
	var lost []string
	for line := range strings.SplitSeq(string(cur), newlineStr) {
		if left[line] > 0 {
			left[line]--
			continue
		}
		if strings.TrimSpace(line) != "" {
			lost = append(lost, line)
		}
	}
	return lost
}

func (st *state) showLost(path string, lost []string) {
	st.warn(fmt.Sprintf("--force replaces %s, and %d line(s) of it are lost", path, len(lost)))
	if len(lost) == 0 {
		return
	}
	st.humanf("lost from %s:\n", path)
	for _, line := range lost {
		st.humanf("  - %s\n", untrusted.Line(line))
	}
}

func (st *state) previewControl(c *control) {
	path := reviewDotName + "/" + c.name
	st.humanf("--- %s (%s) ---\n", path, c.status)
	switch c.status {
	case statusKeep:
		return
	case statusAdd:
		st.humanf("%s\n", strings.Trim(c.tail, newlineStr))
		return
	case statusOverwrite:
		st.showLost(path, c.lost)
	}
	st.humanf("%s\n", strings.TrimSuffix(c.body, newlineStr))
}

// planned says in one line what this run does to every file.
func (st *state) planned(controls []control, wfStatus string) string {
	var parts []string
	for i := range controls {
		path := reviewDotName + "/" + controls[i].name
		switch controls[i].status {
		case statusCreate:
			parts = append(parts, "writes "+path)
		case statusAdd:
			parts = append(parts, "adds "+strings.Join(controls[i].added, ", ")+" to "+path)
		}
	}
	switch wfStatus {
	case statusCreate:
		parts = append(parts, "writes "+st.ci.path())
	case statusPresent:
		parts = append(parts, "leaves "+st.ci.path()+" as it is")
	}
	return strings.Join(parts, "; ")
}
