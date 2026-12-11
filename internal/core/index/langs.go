package indexcore

import (
	"path"
	"slices"
	"strings"
)

type language string

const (
	langGo         language = "go"
	langTypeScript language = "typescript"
	langJavaScript language = "javascript"
	langPython     language = "python"
)

func (l language) family() language {
	if l == langJavaScript {
		return langTypeScript
	}
	return l
}

func (l language) sameFamily(other language) bool { return l.family() == other.family() }

const (
	wordAs        = "as"
	wordAsync     = "async"
	wordAbstract  = "abstract"
	wordClass     = "class"
	wordCatch     = "catch"
	wordConst     = "const"
	wordDeclare   = "declare"
	wordDefault   = "default"
	wordDef       = "def"
	wordDelete    = "delete"
	wordElse      = "else"
	wordEnum      = "enum"
	wordExport    = "export"
	wordFor       = "for"
	wordFrom      = "from"
	wordFunc      = "func"
	wordFunction  = "function"
	wordImport    = "import"
	wordInterface = "interface"
	wordLet       = "let"
	wordMethod    = "method"
	wordNew       = "new"
	wordReturn    = "return"
	wordRequire   = "require"
	wordType      = "type"
	wordTypeof    = "typeof"
	wordVar       = "var"
	wordWhile     = "while"
	wordWith      = "with"
)

const (
	punctArrow      = "=>"
	punctAssign     = "="
	punctAt         = "@"
	punctBrace      = "{"
	punctBraceEnd   = "}"
	punctBracket    = "["
	punctBracketEnd = "]"
	punctDot        = "."
	punctOptional   = "?."
	punctParen      = "("
	punctParenEnd   = ")"
	punctSemi       = ";"
)

func bracketStep(text string) int {
	switch text {
	case punctParen, punctBracket, punctBrace:
		return 1
	case punctParenEnd, punctBracketEnd, punctBraceEnd:
		return -1
	default:
		return 0
	}
}

var sourceLanguages = map[string]language{
	".go":  langGo,
	".ts":  langTypeScript,
	".tsx": langTypeScript,
	".mts": langTypeScript,
	".cts": langTypeScript,
	".js":  langJavaScript,
	".jsx": langJavaScript,
	".mjs": langJavaScript,
	".cjs": langJavaScript,
	".py":  langPython,
	".pyi": langPython,
}

func indexedLanguage(p string) language { return sourceLanguages[path.Ext(p)] }

func fileLanguage(f *treeFile) language {
	if f.Language == "" {
		return langGo
	}
	return language(f.Language)
}

func scanShard(blob string, src []byte, lang language, maxRefs int) shard {
	out := newShard(blob, lang, maxRefs)
	buf := newFileBuf(maxRefs)
	if lang.family() == langPython {
		scanPython(src, &buf)
	} else {
		scanTypeScript(src, &buf)
	}

	out.Imports, out.Decls = buf.imports, buf.decls
	out.Refs, out.RefsTruncated = buf.refs.refs, buf.refs.truncated
	return out
}

type fileBuf struct {
	imports []importEntry
	decls   []decl
	refs    refBuffer
}

func newFileBuf(maxRefs int) fileBuf { return fileBuf{refs: newRefBuffer(maxRefs)} }

func (b *fileBuf) addImport(module, name string) {
	entry := importEntry{Path: module, Name: name}
	if module == "" || slices.Contains(b.imports, entry) {
		return
	}
	b.imports = append(b.imports, entry)
}

func (b *fileBuf) addDecl(name, kind, recv string, line int, exported bool) {
	if name != "" {
		b.decls = append(b.decls, decl{Name: name, Kind: kind, Recv: recv, Line: line, Exported: exported})
	}
}

func (b *fileBuf) addCall(name, kind, qualifier string, line, col int) {
	if name != "" {
		b.refs.add(ref{Name: name, Kind: kind, Qualifier: qualifier, Line: line, Col: col, Selector: kind == KindMethod})
	}
}

func testPath(lang language, p string) bool {
	base := path.Base(p)
	switch lang.family() {
	case langGo:
		return strings.HasSuffix(p, testSuffix)
	case langTypeScript:
		return strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") || hasDirSegment(p, "__tests__")
	case langPython:
		return strings.HasPrefix(base, "test_") || strings.HasSuffix(base, "_test.py") ||
			base == "conftest.py" || hasDirSegment(p, "tests") || hasDirSegment(p, "test")
	default:
		return false
	}
}

func hasDirSegment(p, name string) bool {
	for dir := range strings.SplitSeq(path.Dir(p), "/") {
		if dir == name {
			return true
		}
	}
	return false
}

func (b *fileBuf) importsName(name string) bool {
	for _, imp := range b.imports {
		if imp.Name == name {
			return true
		}
	}
	return false
}
