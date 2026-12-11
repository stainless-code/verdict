package indexcore

import (
	"slices"
	"strings"
)

const (
	tsIdent = iota
	tsPunct
	tsValue
)

const (
	tsMaxDepth   = 32
	tsMaxRewinds = 64
	tsMaxHeader  = 400
)

const tsNonASCII = 0x80

const tsNewSelector = 3

const tsDecoratorHead = 3

type tsToken struct {
	text string
	kind int
	line int
	col  int
}

var tsReserved = map[string]bool{
	"break": true, "case": true, wordCatch: true, wordClass: true, wordConst: true,
	"continue": true, "debugger": true, "default": true, wordDelete: true,
	"do": true, wordElse: true, wordEnum: true, wordExport: true, "extends": true,
	"false": true, "finally": true, wordFor: true, wordFunction: true, "if": true,
	wordImport: true, "in": true, "instanceof": true, wordLet: true, wordNew: true,
	"null": true, wordReturn: true, "super": true, "switch": true, "this": true,
	"throw": true, "try": true, wordTypeof: true, wordVar: true,
	"void": true, wordWhile: true, wordWith: true,
}

var tsRegexAfter = map[string]bool{
	wordReturn: true, wordTypeof: true, "instanceof": true, "in": true, "of": true,
	wordNew: true, wordDelete: true, "void": true, "case": true, "do": true,
	wordElse: true, "yield": true, "await": true, "throw": true,
}

var tsControlParens = map[string]bool{
	"if": true, wordFor: true, wordWhile: true, "switch": true, wordCatch: true, wordWith: true,
}

var tsContextual = map[string]bool{
	"extends": true, "implements": true, "keyof": true, wordTypeof: true,
	wordAs: true, "is": true, "in": true, "of": true, wordNew: true,
}

var tsDeclPrefixes = map[string]bool{
	wordEnum: true, wordType: true, wordInterface: true, wordClass: true,
	wordFunction: true, wordAsync: true, wordDeclare: true, wordAbstract: true,
	"namespace": true, "module": true,
}

var tsMemberModifiers = map[string]bool{
	"static": true, wordAsync: true, "get": true, "set": true, "readonly": true,
	"public": true, "private": true, "protected": true, "override": true,
	wordDeclare: true, wordAbstract: true, "accessor": true,
}

var tsPuncts = []string{
	">>>=", "...", "===", "!==", "**=", "<<=", ">>=", ">>>", "&&=", "||=", "??=",
	"=>", "==", "!=", "<=", ">=", "&&", "||", "??", "?.", "++", "--", "+=", "-=",
	"*=", "/=", "%=", "&=", "|=", "^=", "**", "<<", ">>",
}

type tsLexer struct {
	src       []byte
	tokens    []tsToken
	parens    []bool
	prev      tsToken
	pos       int
	line      int
	lineStart int
	depth     int
	rewinds   int
	hasPrev   bool
	lastParen bool
}

func scanTypeScript(src []byte, buf *fileBuf) {
	l := &tsLexer{src: src, line: 1}
	for l.pos < len(src) {
		l.lex()
	}
	tsExtract(l.tokens, buf)
}

func (l *tsLexer) lex() {
	if !l.skipSpace() && l.pos < len(l.src) {
		l.lexToken()
	}
}

func (l *tsLexer) lexToken() {
	line, col := l.line, l.pos-l.lineStart+1
	switch c := l.src[l.pos]; {
	case c == '`':
		l.lexTemplate(line, col)
	case c == '\'' || c == '"':
		l.lexString(c, line, col)
	case c == '/':
		l.lexSlash(line, col)
	case isDigit(c):
		l.lexNumber(line, col)
	case c == '#':
		l.lexPrivate(line, col)
	case isIdentStart(c):
		l.lexIdent(line, col)
	case l.lexJSX():
	default:
		l.lexPunct(line, col)
	}
}

func (l *tsLexer) lexSlash(line, col int) {
	if !l.regexAllowed() || !l.lexRegex(line, col) {
		l.lexPunct(line, col)
	}
}

func (l *tsLexer) skipSpace() bool {
	start := l.pos
	for l.pos < len(l.src) {
		if !l.skipTrivia() {
			break
		}
	}
	return l.pos != start
}

func (l *tsLexer) skipTrivia() bool {
	switch c := l.src[l.pos]; {
	case c == ' ' || c == '\t' || c == '\r' || c == '\n':
		l.advance(1)
	case c == '/' && l.next(1) == '/':
		l.skipLineComment()
	case c == '/' && l.next(1) == '*':
		l.skipBlockComment()
	default:
		return false
	}
	return true
}

func (l *tsLexer) skipLineComment() {
	for l.pos < len(l.src) && l.src[l.pos] != '\n' {
		l.advance(1)
	}
}

func (l *tsLexer) skipBlockComment() {
	l.advance(2)
	for l.pos < len(l.src) {
		if l.src[l.pos] == '*' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '/' {
			l.advance(2)
			return
		}
		l.advance(1)
	}
}

func (l *tsLexer) advance(n int) {
	end := min(l.pos+n, len(l.src))
	for i := l.pos; i < end; i++ {
		if l.src[i] == '\n' {
			l.line++
			l.lineStart = i + 1
		}
	}
	l.pos = end
}

func (l *tsLexer) emit(kind int, text string, line, col int) {
	if kind == tsPunct {
		l.parenStep(text)
	}
	t := tsToken{text: text, kind: kind, line: line, col: col}
	l.tokens = append(l.tokens, t)
	l.prev, l.hasPrev = t, true
}

func (l *tsLexer) parenStep(text string) {
	switch text {
	case punctParen:
		l.parens = append(l.parens, l.hasPrev && l.prev.kind == tsIdent && tsControlParens[l.prev.text])
	case punctParenEnd:
		n := len(l.parens)
		l.lastParen = n > 0 && l.parens[n-1]
		if n > 0 {
			l.parens = l.parens[:n-1]
		}
	}
}

func (l *tsLexer) lexString(quote byte, line, col int) {
	start := l.pos
	l.advance(1)
	for l.pos < len(l.src) {
		switch l.src[l.pos] {
		case '\\':
			l.advance(2)
		case quote:
			l.advance(1)
			l.emit(tsValue, l.literal(start), line, col)
			return
		case '\n':
			l.emit(tsValue, l.literal(start), line, col)
			return
		default:
			l.advance(1)
		}
	}
	l.emit(tsValue, l.literal(start), line, col)
}

func (l *tsLexer) next(n int) byte {
	if l.pos+n >= len(l.src) {
		return 0
	}
	return l.src[l.pos+n]
}

func (l *tsLexer) literal(start int) string { return string(l.src[start:l.pos]) }

func (l *tsLexer) lexTemplate(line, col int) {
	l.advance(1)
	for l.pos < len(l.src) {
		switch c := l.src[l.pos]; {
		case c == '\\':
			l.advance(2)
		case c == '`':
			l.advance(1)
			l.emit(tsValue, "", line, col)
			return
		case c == '$' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '{':
			l.advance(2)
			l.emit(tsValue, "", line, col)
			l.lexInterpolation()
		default:
			l.advance(1)
		}
	}
	l.emit(tsValue, "", line, col)
}

func (l *tsLexer) lexInterpolation() {
	if l.depth >= tsMaxDepth {
		return
	}
	l.depth++
	budget := len(l.src)
	for l.pos < len(l.src) && budget > 0 {
		budget--
		if l.skipSpace() {
			continue
		}
		switch l.src[l.pos] {
		case '{':
			l.advance(1)
			l.lexInterpolation()
			continue
		case '}':
			l.advance(1)
			l.depth--
			return
		default:
		}
		l.lex()
	}
	l.depth--
}

func (l *tsLexer) lexRegex(line, col int) bool {
	inClass := false
	for i := l.pos + 1; i < len(l.src); i++ {
		switch c := l.src[i]; {
		case c == '\n':
			return false
		case c == '\\':
			i++
		case c == '[':
			inClass = true
		case c == ']':
			inClass = false
		case c == '/' && !inClass:
			l.regexEnd(i, line, col)
			return true
		}
	}
	return false
}

func (l *tsLexer) regexEnd(end, line, col int) {
	start := l.pos
	i := end + 1
	for i < len(l.src) && isIdentPart(l.src[i]) {
		i++
	}
	l.advance(i - l.pos)
	l.emit(tsValue, l.literal(start), line, col)
}

func (l *tsLexer) regexAllowed() bool {
	if !l.hasPrev {
		return true
	}
	switch l.prev.kind {
	case tsValue:
		return false
	case tsPunct:
		switch l.prev.text {
		case punctParenEnd, "]", "++", "--":
			return l.prev.text == punctParenEnd && l.lastParen
		default:
			return true
		}
	default:
		return tsRegexAfter[l.prev.text]
	}
}

func (l *tsLexer) lexNumber(line, col int) {
	start := l.pos
	for l.pos < len(l.src) && (isIdentPart(l.src[l.pos]) || l.src[l.pos] == '.') {
		l.advance(1)
	}
	l.emit(tsValue, l.literal(start), line, col)
}

func (l *tsLexer) lexPrivate(line, col int) {
	start := l.pos
	l.advance(1)
	if l.pos >= len(l.src) || !isIdentStart(l.src[l.pos]) {
		l.emit(tsPunct, "#", line, col)
		return
	}
	for l.pos < len(l.src) && isIdentPart(l.src[l.pos]) {
		l.advance(1)
	}
	l.emit(tsIdent, string(l.src[start:l.pos]), line, col)
}

func (l *tsLexer) lexIdent(line, col int) {
	start := l.pos
	for l.pos < len(l.src) && isIdentPart(l.src[l.pos]) {
		l.advance(1)
	}
	l.emit(tsIdent, string(l.src[start:l.pos]), line, col)
}

func (l *tsLexer) lexPunct(line, col int) {
	text := l.punctText()
	l.advance(len(text))
	l.emit(tsPunct, text, line, col)
}

func (l *tsLexer) punctText() string {
	rest := l.src[l.pos:]
	for _, form := range tsPuncts {
		if len(form) <= len(rest) && string(rest[:len(form)]) == form {
			return form
		}
	}
	return string(rest[:1])
}

func isIdentStart(c byte) bool {
	return c == '_' || c == '$' || isAlpha(c) || c >= tsNonASCII
}

func isIdentPart(c byte) bool { return isIdentStart(c) || isDigit(c) }

func isAlpha(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

type tsMark struct {
	prev      tsToken
	pos       int
	line      int
	lineStart int
	tokens    int
	parens    int
	hasPrev   bool
	lastParen bool
}

func (l *tsLexer) mark() *tsMark {
	return &tsMark{
		pos: l.pos, line: l.line, lineStart: l.lineStart, tokens: len(l.tokens),
		parens: len(l.parens), prev: l.prev, hasPrev: l.hasPrev, lastParen: l.lastParen,
	}
}

func (l *tsLexer) rewind(m *tsMark) {
	l.pos, l.line, l.lineStart = m.pos, m.line, m.lineStart
	l.tokens, l.parens = l.tokens[:m.tokens], l.parens[:m.parens]
	l.prev, l.hasPrev, l.lastParen = m.prev, m.hasPrev, m.lastParen
}

func (l *tsLexer) lexJSX() bool {
	if l.src[l.pos] != '<' || l.rewinds >= tsMaxRewinds || l.depth >= tsMaxDepth || !l.jsxStart() {
		return false
	}
	m := l.mark()
	if !l.jsxElement() {
		l.rewind(m)
		l.rewinds++
		return false
	}
	return true
}

func (l *tsLexer) jsxStart() bool {
	if l.pos+1 >= len(l.src) {
		return false
	}
	next := l.src[l.pos+1]
	if next != '>' && next != '/' && !isIdentStart(next) {
		return false
	}
	if !l.hasPrev {
		return true
	}
	if l.prev.kind == tsPunct {
		return l.prev.text != punctParenEnd && l.prev.text != "]"
	}
	return tsRegexAfter[l.prev.text]
}

func (l *tsLexer) jsxElement() bool {
	l.advance(1)
	name := l.jsxName()
	if name == "" {
		return l.jsxFragment()
	}
	if !l.jsxAttributes() {
		return false
	}
	if l.eat("/>") {
		return true
	}
	if !l.eat(">") {
		return false
	}
	if l.jsxArrow() {
		return false
	}
	return l.jsxChildren(name)
}

func (l *tsLexer) jsxFragment() bool {
	return l.eat(">") && l.jsxChildren("")
}

func (l *tsLexer) jsxArrow() bool {
	for i := l.pos; i < len(l.src); i++ {
		switch l.src[i] {
		case ' ', '\t', '\r', '\n':
		case '(':
			return true
		default:
			return false
		}
	}
	return false
}

func (l *tsLexer) jsxName() string {
	start := l.pos
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		if isIdentPart(c) || c == '.' || c == ':' || c == '-' {
			l.advance(1)
			continue
		}
		break
	}
	return string(l.src[start:l.pos])
}

func (l *tsLexer) jsxAttributes() bool {
	for l.pos < len(l.src) {
		switch c := l.src[l.pos]; {
		case c == '>':
			return true
		case c == '/' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '>':
			return true
		case c == '"' || c == '\'':
			l.jsxAttrString(c)
		case c == '{':
			l.advance(1)
			l.lexInterpolation()
		case c == '<':
			return false
		default:
			l.advance(1)
		}
	}
	return false
}

func (l *tsLexer) jsxAttrString(quote byte) {
	l.advance(1)
	for l.pos < len(l.src) && l.src[l.pos] != quote && l.src[l.pos] != '\n' {
		l.advance(1)
	}
	if l.pos < len(l.src) && l.src[l.pos] == quote {
		l.advance(1)
	}
}

func (l *tsLexer) jsxChildren(name string) bool {
	for l.pos < len(l.src) {
		switch l.src[l.pos] {
		case '{':
			l.advance(1)
			l.lexInterpolation()
		case '<':
			ok, closed := l.jsxChild(name)
			if !ok || closed {
				return ok
			}
		default:
			l.advance(1)
		}
	}
	return false
}

func (l *tsLexer) jsxChild(name string) (bool, bool) {
	if l.jsxClose() {
		return l.jsxClosing(name), true
	}
	return l.jsxElement(), false
}

func (l *tsLexer) jsxClose() bool {
	if l.src[l.pos] != '<' || l.pos+1 >= len(l.src) || l.src[l.pos+1] != '/' {
		return false
	}
	l.advance(2)
	return true
}

func (l *tsLexer) jsxClosing(name string) bool {
	closing := l.jsxName()
	for l.pos < len(l.src) {
		switch l.src[l.pos] {
		case '>':
			l.advance(1)
			return closing == name
		case ' ', '\t', '\r', '\n':
			l.advance(1)
		default:
			return false
		}
	}
	return false
}

func (l *tsLexer) eat(prefix string) bool {
	if len(l.src)-l.pos < len(prefix) || string(l.src[l.pos:l.pos+len(prefix)]) != prefix {
		return false
	}
	l.advance(len(prefix))
	return true
}

func tsExtract(tokens []tsToken, buf *fileBuf) int {
	x := &tsExtractor{
		tokens: tokens, buf: buf, skip: map[int]bool{},
		match: tsPairs(tokens), depth: tsBraceDepths(tokens),
	}
	x.blocks = tsBlocks(x.depth, tokens)
	x.inside, x.outer = tsBlockIndex(x.blocks, len(tokens))
	x.imports()
	x.declarations()
	x.calls()
	return x.blockVisits
}

type tsExtractor struct {
	skip        map[int]bool
	buf         *fileBuf
	tokens      []tsToken
	match       []int
	depth       []int
	blocks      []tsBlock
	inside      []int
	outer       []int
	blockVisits int
}

type tsBlock struct {
	name  string
	kind  int
	open  int
	close int
	depth int
}

func tsPairs(tokens []tsToken) []int {
	match := make([]int, len(tokens))
	for i := range match {
		match[i] = -1
	}
	var open []int
	for i, t := range tokens {
		if t.kind == tsPunct {
			open = pairToken(t.text, i, open, match)
		}
	}
	return match
}

func pairToken(text string, i int, open []int, match []int) []int {
	step := bracketStep(text)
	switch {
	case step > 0:
		return append(open, i)
	case step == 0 || len(open) == 0:
		return open
	default:
	}
	j := open[len(open)-1]
	match[i], match[j] = j, i
	return open[:len(open)-1]
}

func tsBraceDepths(tokens []tsToken) []int {
	depth := make([]int, len(tokens))
	n := 0
	for i, t := range tokens {
		if t.kind == tsPunct && t.text == punctBraceEnd && n > 0 {
			n--
		}
		depth[i] = n
		if t.kind == tsPunct && t.text == punctBrace {
			n++
		}
	}
	return depth
}

const (
	blockClass = iota
	blockInterface
	blockType
)

const tsBlockNest = 8

var tsBlockKinds = map[string]int{
	wordClass: blockClass, wordInterface: blockInterface, wordEnum: blockInterface, wordType: blockType,
}

func tsBlocks(depth []int, tokens []tsToken) []tsBlock {
	var blocks []tsBlock
	for i, t := range tokens {
		if t.kind != tsIdent || !tsBlockStart(tokens, i) {
			continue
		}
		name := tokens[i+1].text
		open := tsBlockBody(tokens, i+2)
		if open < 0 {
			continue
		}
		blocks = append(blocks, tsBlock{
			kind: tsBlockKinds[t.text], name: name, open: open,
			close: tsPairClose(tokens, open), depth: depth[open],
		})
	}
	return blocks
}

func tsBlockStart(tokens []tsToken, i int) bool {
	if _, ok := tsBlockKinds[tokens[i].text]; !ok {
		return false
	}
	if i > 0 && tokens[i-1].text == punctDot {
		return false
	}
	if i+1 >= len(tokens) || tokens[i+1].kind != tsIdent || tsReserved[tokens[i+1].text] {
		return false
	}
	if tokens[i].text == wordType && i > 0 && !tsTypeAliasPrefix(tokens[i-1]) {
		return false
	}
	return true
}

func tsTypeAliasPrefix(prev tsToken) bool {
	return prev.kind == tsPunct || prev.text == wordExport || prev.text == wordDeclare
}

func tsBlockBody(tokens []tsToken, from int) int {
	for j := from; j < len(tokens) && j < from+tsMaxHeader; j++ {
		if tsHeaderEnds(tokens, j) {
			return -1
		}
		if tsBodyOpen(tokens, j) {
			return j
		}
	}
	return -1
}

func tsHeaderEnds(tokens []tsToken, j int) bool {
	return tokens[j].kind == tsPunct && tokens[j].text == punctSemi
}

func tsBodyOpen(tokens []tsToken, j int) bool {
	if tokens[j].kind != tsPunct || tokens[j].text != punctBrace {
		return false
	}
	prev := tokens[j-1]
	return prev.text == punctAssign || prev.kind == tsIdent && !tsContextual[prev.text]
}

func tsPairClose(tokens []tsToken, open int) int {
	n := 0
	for i := open; i < len(tokens); i++ {
		if tokens[i].kind != tsPunct || tokens[i].text != punctBrace && tokens[i].text != punctBraceEnd {
			continue
		}
		n += bracketStep(tokens[i].text)
		if n == 0 {
			return i
		}
	}
	return len(tokens)
}

func tsBlockIndex(blocks []tsBlock, tokens int) (inside, outer []int) {
	inside, outer = negIndex(tokens), negIndex(len(blocks))
	s := &blockStack{blocks: blocks, outer: outer, open: make([]int, 0, tsBlockNest)}
	for i := range inside {
		s.enter(i)
		s.leave(i)
		inside[i] = s.top()
	}
	return inside, outer
}

type blockStack struct {
	blocks []tsBlock
	outer  []int
	open   []int
	next   int
}

func (s *blockStack) enter(i int) {
	for s.next < len(s.blocks) && s.blocks[s.next].open < i {
		s.outer[s.next] = s.top()
		s.open = append(s.open, s.next)
		s.next++
	}
}

func (s *blockStack) leave(i int) {
	for len(s.open) > 0 && s.blocks[s.open[len(s.open)-1]].close <= i {
		s.open = s.open[:len(s.open)-1]
	}
}

func (s *blockStack) top() int {
	if len(s.open) == 0 {
		return -1
	}
	return s.open[len(s.open)-1]
}

func negIndex(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = -1
	}
	return out
}

func (x *tsExtractor) enclosingBlock(i int) *tsBlock {
	if b := x.inside[i]; b >= 0 {
		return x.blockAt(b)
	}
	return nil
}

func (x *tsExtractor) blockAt(i int) *tsBlock {
	x.blockVisits++
	return &x.blocks[i]
}

func (x *tsExtractor) classMember(i int) *tsBlock {
	block := x.enclosingBlock(i)
	if block == nil || block.kind != blockClass || x.depth[i] != block.depth+1 || !x.memberStart(i) {
		return nil
	}
	return block
}

func (x *tsExtractor) memberStart(i int) bool {
	switch prev := x.prevText(i); prev {
	case punctBrace, punctBraceEnd, punctSemi, "*":
		return true
	default:
		return tsMemberModifiers[prev] || x.afterDecorator(i) || x.afterMemberValue(i)
	}
}

func (x *tsExtractor) afterDecorator(i int) bool {
	if i < tsDecoratorHead || x.text(i-1) != punctParenEnd {
		return false
	}
	open := x.match[i-1]
	return open > 1 && x.tokens[open-1].kind == tsIdent && x.tokens[open-2].text == punctAt
}

func (x *tsExtractor) afterMemberValue(i int) bool {
	if i == 0 || x.tokens[i].line <= x.tokens[i-1].line {
		return false
	}
	return x.memberValueEnd(i - 1)
}

func (x *tsExtractor) memberValueEnd(j int) bool {
	t := x.tokens[j]
	switch t.kind {
	case tsValue:
		return true
	case tsIdent:
		return !tsReserved[t.text]
	default:
		return t.text == punctParenEnd || t.text == punctBracketEnd ||
			t.text == punctBraceEnd || t.text == "++" || t.text == "--"
	}
}

func (x *tsExtractor) imports() {
	for i, t := range x.tokens {
		if t.kind != tsIdent {
			continue
		}
		switch t.text {
		case wordRequire:
			x.requireEdge(i)
		case wordImport:
			x.esEdge(i + 1)
		case wordExport:
			x.reExportEdge(i + 1)
		default:
		}
	}
}

func (x *tsExtractor) esEdge(i int) {
	if x.requireAssign(i) {
		return
	}
	if i < len(x.tokens) && x.tokens[i].text == wordType && i+1 < len(x.tokens) && x.tokens[i+1].kind != tsValue {
		i++
	}
	if i >= len(x.tokens) {
		return
	}
	switch {
	case x.tokens[i].text == punctParen:
		x.buf.addImport(x.specifier(i+1), "")
	case x.tokens[i].kind == tsValue:
		x.buf.addImport(x.specifier(i), "")
	default:
		names, module := x.bindingNames(i)
		x.addBindings(module, names)
	}
}

func (x *tsExtractor) reExportEdge(i int) {
	if _, module := x.bindingNames(i); module != "" {
		x.buf.addImport(module, "")
	}
}

func (x *tsExtractor) requireAssign(i int) bool {
	return i+2 < len(x.tokens) && x.tokens[i].kind == tsIdent && x.tokens[i+1].text == punctAssign &&
		x.tokens[i+2].text == wordRequire
}

func (x *tsExtractor) requireEdge(i int) {
	if i+2 >= len(x.tokens) || x.tokens[i+1].text != punctParen || x.tokens[i+2].kind != tsValue {
		return
	}
	x.buf.addImport(x.specifier(i+2), x.requireBinding(i))
}

func (x *tsExtractor) requireBinding(i int) string {
	if i >= 2 && x.tokens[i-1].text == punctAssign && x.tokens[i-2].kind == tsIdent {
		return x.tokens[i-2].text
	}
	return ""
}

func (x *tsExtractor) bindingNames(start int) ([]string, string) {
	var names []string
	for i := start; i < len(x.tokens) && i < start+tsMaxHeader; i++ {
		if x.text(i) == wordFrom {
			return names, x.specifier(i + 1)
		}
		if x.clauseEnds(i) {
			return names, ""
		}
		names, i = x.bindingStep(names, i)
	}
	return names, ""
}

func (x *tsExtractor) clauseEnds(i int) bool {
	switch x.text(i) {
	case punctSemi, wordImport, wordExport:
		return true
	default:
		return false
	}
}

func (x *tsExtractor) bindingStep(names []string, i int) ([]string, int) {
	t := x.tokens[i]
	if t.text == punctBrace && x.match[i] > 0 {
		return append(names, x.namedBindings(i+1, x.match[i])...), x.match[i]
	}
	if t.text == "*" && x.text(i+1) == wordAs {
		return append(names, x.text(i+2)), i + 2
	}
	if x.bindable(i) {
		return append(names, t.text), i
	}
	return names, i
}

func (x *tsExtractor) bindable(i int) bool {
	t := x.tokens[i]
	return t.kind == tsIdent && !tsReserved[t.text] && t.text != wordType && t.text != wordAs
}

func (x *tsExtractor) namedBindings(from, end int) []string {
	var names []string
	for j := from; j < end; j++ {
		t := x.tokens[j]
		if t.kind != tsIdent || tsReserved[t.text] || t.text == wordType {
			continue
		}
		if j+2 < end && x.text(j+1) == wordAs && x.tokens[j+2].kind == tsIdent {
			names = append(names, x.tokens[j+2].text)
			j += 2
			continue
		}
		names = append(names, t.text)
	}
	return names
}

func (x *tsExtractor) specifier(i int) string {
	if i < len(x.tokens) && x.tokens[i].kind == tsValue {
		return strings.Trim(x.tokens[i].text, `'"`)
	}
	return ""
}

func (x *tsExtractor) addBindings(module string, names []string) {
	if module == "" {
		return
	}
	if len(names) == 0 {
		x.buf.addImport(module, "")
		return
	}
	for _, name := range names {
		x.buf.addImport(module, name)
	}
}

func (x *tsExtractor) declarations() {
	for i, t := range x.tokens {
		if t.kind != tsIdent {
			continue
		}
		if class := x.classMember(i); class != nil {
			x.member(i, class)
			continue
		}
		if x.depth[i] != 0 {
			continue
		}
		x.declaration(i)
	}
}

func (x *tsExtractor) declaration(i int) {
	name, kind, ok := tsDecl(x.tokens, i)
	if !ok {
		return
	}
	x.skip[name] = true
	if kind != wordFunc && kind != wordMethod && x.arrowBinding(name+1) {
		kind = wordFunc
	}
	x.buf.addDecl(x.tokens[name].text, kind, "", x.tokens[name].line, x.exported(i))
}

func tsDecl(tokens []tsToken, i int) (int, string, bool) {
	switch tokens[i].text {
	case "function":
		return tsNamed(tokens, i, wordFunc)
	case wordConst:
		return tsNamed(tokens, i, wordConst)
	case wordLet, wordVar:
		return tsNamed(tokens, i, wordVar)
	case wordClass, "enum":
		return tsNamed(tokens, i, wordType)
	case wordInterface:
		return tsHeader(tokens, i, wordType, punctBrace, "<", "extends")
	case wordType:
		return tsHeader(tokens, i, wordType, punctAssign, "<", "extends")
	default:
		return 0, "", false
	}
}

func tsNamed(tokens []tsToken, i int, kind string) (int, string, bool) {
	j := i + 1
	if j < len(tokens) && tokens[j].kind == tsPunct && tokens[j].text == "*" {
		j++
	}
	if j >= len(tokens) || tokens[j].kind != tsIdent || tsReserved[tokens[j].text] || tsDeclPrefixes[tokens[j].text] {
		return 0, "", false
	}
	return j, kind, true
}

func tsHeader(tokens []tsToken, i int, kind string, body ...string) (int, string, bool) {
	j, kind, ok := tsNamed(tokens, i, kind)
	if !ok || j+1 >= len(tokens) {
		return 0, "", false
	}
	if slices.Contains(body, tokens[j+1].text) {
		return j, kind, true
	}
	return 0, "", false
}

func (x *tsExtractor) arrowBinding(i int) bool {
	if x.text(i) != punctAssign {
		return false
	}
	for j := i + 1; j < len(x.tokens) && j < i+tsMaxHeader; j++ {
		switch x.text(j) {
		case wordFunction, punctArrow:
			return true
		case punctSemi, punctBraceEnd:
			return false
		}
	}
	return false
}

func (x *tsExtractor) member(i int, class *tsBlock) {
	if class.name == "" || tsReserved[x.tokens[i].text] {
		return
	}
	if prev := x.prevText(i); prev == punctDot || prev == "?." || prev == wordNew {
		return
	}
	if i+1 >= len(x.tokens) {
		return
	}
	if x.tokens[i+1].text != punctParen && !x.arrowBinding(i+1) {
		return
	}
	x.skip[i] = true
	x.buf.addDecl(x.tokens[i].text, wordMethod, class.name, x.tokens[i].line, !strings.HasPrefix(x.tokens[i].text, "#"))
}

func (x *tsExtractor) exported(i int) bool {
	j := i - 1
	for j >= 0 && tsExportModifier(x.text(j)) {
		j--
	}
	return x.text(j) == wordExport
}

func tsExportModifier(word string) bool {
	switch word {
	case wordAsync, wordDefault, wordDeclare, wordAbstract:
		return true
	default:
		return false
	}
}

func (x *tsExtractor) calls() {
	for i := range x.tokens {
		if x.callCallee(i) {
			t := x.tokens[i]
			x.buf.addCall(t.text, x.callKind(i), x.callQualifier(i), t.line, t.col)
		}
	}
}

func (x *tsExtractor) callCallee(i int) bool {
	t := x.tokens[i]
	return t.kind == tsIdent && !tsReserved[t.text] && !x.skip[i] && x.callParen(i) && !x.inTypeBlock(i)
}

func (x *tsExtractor) callKind(i int) string {
	prev := x.prevText(i)
	if (prev == punctDot || prev == punctOptional) && !x.newCall(i) {
		return KindMethod
	}
	return KindCall
}

func (x *tsExtractor) callQualifier(i int) string {
	prev := x.prevText(i)
	if i < 2 || (prev != punctDot && prev != punctOptional) || x.tokens[i-2].kind != tsIdent {
		return ""
	}
	start := i - 2
	for start >= 2 && (x.text(start-1) == punctDot || x.text(start-1) == punctOptional) && x.tokens[start-2].kind == tsIdent {
		start -= 2
	}
	name := x.text(start)
	if x.shadowed(name, start) {
		return ""
	}
	return name
}

func (x *tsExtractor) shadowed(name string, call int) bool {
	if !x.buf.importsName(name) {
		return false
	}
	for i := range call {
		if x.text(i) != name || x.tokens[i].kind != tsIdent || x.text(i-1) == punctDot {
			continue
		}
		if x.bindingActive(i, call) {
			return true
		}
	}
	return false
}

func (x *tsExtractor) bindingActive(i, call int) bool {
	assignment := i + 1
	callee := assignment + 1
	paren := callee + 1
	if x.text(assignment) == punctAssign && x.text(callee) == wordRequire &&
		x.text(paren) == punctParen && x.specifier(paren+1) != "" {
		return false
	}
	binding := x.text(i+1) == punctAssign || x.text(i-1) == wordLet || x.text(i-1) == wordConst || x.text(i-1) == wordVar
	scope := x.parameterBody(i)
	if !binding && scope < 0 {
		return false
	}
	if scope < 0 {
		scope = x.bindingScope(i)
	}
	return scope < 0 || x.match[scope] > call
}

func (x *tsExtractor) bindingScope(i int) int {
	for j := i - 1; j >= 0; j-- {
		if x.text(j) == punctBrace && x.match[j] > i {
			return j
		}
	}
	return -1
}

func (x *tsExtractor) parameterBody(i int) int {
	if x.text(i-1) != punctParen && x.text(i-1) != "," {
		return -1
	}
	for j := i - 1; j >= 0; j-- {
		if !x.parameterOpen(j, i) {
			continue
		}
		return x.bodyAfter(x.match[j])
	}
	return -1
}

func (x *tsExtractor) parameterOpen(open, parameter int) bool {
	return x.text(open) == punctParen && x.match[open] >= parameter &&
		(!tsControlParens[x.text(open-1)] || x.text(open-1) == wordCatch)
}

func (x *tsExtractor) bodyAfter(end int) int {
	body := end + 1
	if x.text(body) == punctArrow {
		body++
	}
	if x.text(body) == punctBrace {
		return body
	}
	return -1
}

func (x *tsExtractor) callParen(i int) bool {
	next := i + 1
	if next < len(x.tokens) && x.tokens[next].text == "?." {
		next++
	}
	return next < len(x.tokens) && x.tokens[next].text == punctParen
}

func (x *tsExtractor) inTypeBlock(i int) bool {
	for b := x.inside[i]; b >= 0; b = x.outer[b] {
		if x.blockAt(b).kind != blockClass {
			return true
		}
	}
	return false
}

func (x *tsExtractor) text(i int) string {
	if i < 0 || i >= len(x.tokens) {
		return ""
	}
	return x.tokens[i].text
}

func (x *tsExtractor) prevText(i int) string {
	if i == 0 {
		return ""
	}
	return x.tokens[i-1].text
}

func (x *tsExtractor) newCall(i int) bool {
	if x.prevText(i) == wordNew {
		return true
	}
	return i >= tsNewSelector && x.prevText(i) == punctDot && x.tokens[i-tsNewSelector].text == wordNew
}
