package fetchcore

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/evidence"
	"github.com/stainless-code/verdict/internal/readcommon"
)

type issueDoc struct {
	source string
	label  string
	title  string
	body   string
}

func (d issueDoc) document() (body []byte, kept, total int) {
	text := "# " + d.title + "\n\n" + d.body
	if len(text) <= issueMaxBytes {
		return []byte(text), 0, 0
	}
	kept = issueMaxBytes
	for kept > 0 && !utf8.RuneStart(text[kept]) {
		kept--
	}
	marker := fmt.Sprintf("\n[truncated: %d of %d bytes]\n", kept, len(text))
	return []byte(text[:kept] + marker), kept, len(text)
}

func (d issueDoc) contextFile(s *session, role string) contextFile {
	body, kept, total := d.document()
	if total > 0 {
		s.Warn(fmt.Sprintf(msgIssueTruncated, reasonTruncatedBytes,
			fmt.Sprintf("%s kept %d of %d bytes", d.source, kept, total)))
	}
	return contextFile{source: d.source, role: role, ext: issueExt, body: body}
}

func collectExplicitIssues(ctx context.Context, ctx2 *fetchRunCtx, f *Flags) ([]contextFile, error) {
	refs, err := parseIssueRefs(f.Issue, f.Provider, ctx2.repo)
	if err != nil {
		return nil, err
	}
	var files []contextFile
	seen := make(map[string]bool, len(refs))
	for _, ref := range refs {
		file, ok, err := explicitIssueFile(ctx, ctx2, ref, seen)
		if err != nil {
			return nil, err
		}
		if ok {
			files = append(files, file)
		}
	}
	return files, nil
}

func explicitIssueFile(
	ctx context.Context, ctx2 *fetchRunCtx, ref issueRef, seen map[string]bool,
) (contextFile, bool, error) {
	read, err := readUncanceled(ctx, ctx2, ref)
	if err != nil {
		return contextFile{}, false, err
	}
	if !read.ok() {
		ctx2.runner.Warn(read.warn)
		return contextFile{}, false, nil
	}
	key := strings.ToLower(read.doc.source)
	if seen[key] {
		return contextFile{}, false, nil
	}
	seen[key] = true
	return read.doc.contextFile(ctx2.runner, contextRoleSpec), true, nil
}

func readUncanceled(ctx context.Context, ctx2 *fetchRunCtx, ref issueRef) (issueRead, error) {
	if err := ctx.Err(); err != nil {
		return issueRead{}, err
	}
	read := readIssue(ctx, ctx2, ref)
	if err := ctx.Err(); err != nil {
		return issueRead{}, err
	}
	return read, nil
}

func collectLinkedIssues(ctx context.Context, ctx2 *fetchRunCtx) {
	gate := keywordLinkedRefs(ctx2)
	if len(gate) == 0 {
		return
	}
	c := &linkedCollector{ctx2: ctx2}
	c.collect(ctx, gate)
	if len(c.files) > 0 {
		ctx2.contextFiles = dedupeContextFiles(append(ctx2.contextFiles, c.files...))
	}
}

func keywordLinkedRefs(ctx2 *fetchRunCtx) []readcommon.LinkedIssue {
	bundle := readcommon.OpenBundle(ctx2.dir)
	refs := readcommon.ClosingIssueRefs(bundle.StrField(keyTitle), bundle.StrField(keyBody))
	out := refs[:0]
	for _, ref := range refs {
		if ref.Slug == "" || validSlug(ref.Slug) {
			out = append(out, ref)
		}
	}
	return out
}

func warnUnsupportedLinkedIssues(ctx2 *fetchRunCtx, provider string) {
	if len(keywordLinkedRefs(ctx2)) == 0 {
		return
	}
	ctx2.runner.Warn(fmt.Sprintf(msgIssueUnsupported, reasonUnsupported, provider))
}

type issueRead struct {
	doc  issueDoc
	warn string
}

func (r *issueRead) ok() bool { return r.warn == "" }

func readIssue(ctx context.Context, ctx2 *fetchRunCtx, ref issueRef) issueRead {
	fmt.Fprint(ctx2.runner.Human, core.Msgf("» issue %s\n", ref.label()))
	return readGitHubIssue(ctx, ctx2.runner, ref)
}

func capBreach(files []contextFile) string {
	if len(files) > contextMaxFiles {
		return reasonOverFiles
	}
	total := 0
	for _, file := range files {
		total += len(file.body)
	}
	if total > contextMaxBytes {
		return reasonOverBytes
	}
	return ""
}

func checkIssueCaps(files []contextFile) error {
	switch breach := capBreach(files); breach {
	case reasonOverFiles:
		return contextRefusal("context exceeds %d files", contextMaxFiles)
	case reasonOverBytes:
		return contextRefusal("context exceeds %d bytes", contextMaxBytes)
	}
	return nil
}

func specItemCount(files []contextFile) int {
	var blocks []evidence.SpecBlock
	for i, file := range files {
		if file.role == contextRoleSpec {
			blocks = append(blocks, evidence.SpecBlock{Index: i, Text: string(file.body)})
		}
	}
	return len(evidence.EnumerateSpecItems(blocks))
}

type linkedCollector struct {
	ctx2  *fetchRunCtx
	files []contextFile
}

func (c *linkedCollector) collect(ctx context.Context, gate []readcommon.LinkedIssue) {
	candidates := c.fresh(c.candidates(ctx, gate))
	if len(candidates) == 0 {
		return
	}
	if len(candidates) > issueMaxLinked {
		c.ctx2.runner.Warn(fmt.Sprintf(msgIssueOverIssues, reasonOverIssues, issueMaxLinked, len(candidates)))
		candidates = candidates[:issueMaxLinked]
	}
	labels := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		labels = append(labels, candidate.ref.label())
	}
	fmt.Fprint(c.ctx2.runner.Human, core.Msgf("» linked issues: %d (%s)\n", len(candidates), strings.Join(labels, ", ")))
	for i := range candidates {
		read := candidates[i].read(ctx, c.ctx2)
		if !read.ok() {
			c.ctx2.runner.Warn(read.warn)
			continue
		}
		c.add(read.doc)
	}
}

func (c *linkedCollector) candidates(ctx context.Context, gate []readcommon.LinkedIssue) []linkedCandidate {
	nodes, more, text, err := closingIssues(ctx, c.ctx2)
	if err != nil {
		c.ctx2.runner.Warn(fmt.Sprintf(msgIssueUnavailable, issueReason(text, err),
			fmt.Sprintf(msgIssueLinkedReadError, c.ctx2.repo, c.ctx2.pr)))
	}
	if more {
		c.ctx2.runner.Warn(fmt.Sprintf(msgIssueTruncated, reasonTruncatedList,
			fmt.Sprintf("%s#%s kept the first %d linked issues", c.ctx2.repo, c.ctx2.pr, issueMaxGraphQL)))
	}
	return linkedCandidates(gate, nodes, c.ctx2.repo)
}

func (c *linkedCollector) fresh(candidates []linkedCandidate) []linkedCandidate {
	seen := make(map[string]bool, len(c.ctx2.contextFiles)+len(candidates))
	for _, file := range c.ctx2.contextFiles {
		seen[strings.ToLower(file.source)] = true
	}
	out := candidates[:0]
	for _, candidate := range candidates {
		if seen[strings.ToLower(candidate.source())] {
			continue
		}
		out = append(out, candidate)
	}
	return out
}

func (c *linkedCollector) add(doc issueDoc) {
	candidate := doc.contextFile(c.ctx2.runner, contextRoleSpec)
	set := make([]contextFile, 0, len(c.ctx2.contextFiles)+len(c.files)+1)
	set = append(set, c.ctx2.contextFiles...)
	set = append(set, c.files...)
	set = append(set, candidate)
	prospective := dedupeContextFiles(set)
	if breach := capBreach(prospective); breach != "" {
		c.ctx2.runner.Warn(fmt.Sprintf(msgIssueOverCap, breach,
			fmt.Sprintf("%s not added (the bundle would exceed %s)", doc.source, capSentence(breach))))
		return
	}
	if items := specItemCount(prospective); items > evidence.MaxSpecItems {
		candidate.role = contextRoleContext
		c.ctx2.runner.Warn(fmt.Sprintf(msgIssueOverCap, reasonOverItems,
			fmt.Sprintf("%s demoted to context (%d items over the %d-item spec cap)",
				doc.source, items, evidence.MaxSpecItems)))
	}
	c.files = append(c.files, candidate)
}

func capSentence(breach string) string {
	if breach == reasonOverFiles {
		return fmt.Sprintf("%d context files", contextMaxFiles)
	}
	return fmt.Sprintf("%d context bytes", contextMaxBytes)
}
