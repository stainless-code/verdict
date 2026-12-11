package indexcore

import (
	"path"
	"slices"
	"strings"
)

type graphNode struct {
	family language
	dir    string
}

func fileNode(f *treeFile) graphNode {
	return graphNode{family: fileLanguage(f).family(), dir: path.Dir(f.Path)}
}

type moduleKey struct {
	family language
	path   string
}

type importGraph struct {
	byImportPath map[string]string
	dirs         map[moduleKey]bool
	modules      map[moduleKey]bool
	edges        map[graphNode][]graphNode
}

func newImportGraph(t *treeIndex) *importGraph {
	dirs := indexedDirs(t)
	g := &importGraph{
		dirs: dirs, modules: indexedModules(t), byImportPath: importPathDirs(t.Module, dirs),
	}
	g.edges = g.reverseEdges(t)
	return g
}

func indexedDirs(t *treeIndex) map[moduleKey]bool {
	dirs := make(map[moduleKey]bool, len(t.Files))
	for i := range t.Files {
		if f := &t.Files[i]; !f.unreadable() {
			dirs[moduleKey{family: fileLanguage(f).family(), path: path.Dir(f.Path)}] = true
		}
	}
	return dirs
}

func indexedModules(t *treeIndex) map[moduleKey]bool {
	modules := make(map[moduleKey]bool, len(t.Files))
	for i := range t.Files {
		if f := &t.Files[i]; !f.unreadable() {
			modules[moduleKey{family: fileLanguage(f).family(), path: trimSourceExt(f.Path)}] = true
		}
	}
	return modules
}

func (f *treeFile) unreadable() bool {
	return f.Oversize || f.Error != ""
}

func (g *importGraph) reverseEdges(t *treeIndex) map[graphNode][]graphNode {
	froms := make(map[graphNode]map[graphNode]bool)
	for i := range t.Files {
		if f := &t.Files[i]; !f.unreadable() {
			g.addFileEdges(froms, f)
		}
	}
	edges := make(map[graphNode][]graphNode, len(froms))
	for to, from := range froms {
		nodes := make([]graphNode, 0, len(from))
		for node := range from {
			nodes = append(nodes, node)
		}
		slices.SortFunc(nodes, compareNodes)
		edges[to] = nodes
	}
	return edges
}

func (g *importGraph) addFileEdges(froms map[graphNode]map[graphNode]bool, f *treeFile) {
	from := fileNode(f)
	for _, imp := range f.Imports {
		for _, to := range g.importTargets(fileLanguage(f), from.dir, imp) {
			if froms[to] == nil {
				froms[to] = make(map[graphNode]bool)
			}
			froms[to][from] = true
		}
	}
}

func importPathDirs(module string, dirs map[moduleKey]bool) map[string]string {
	byPath := make(map[string]string, len(dirs))
	for key := range dirs {
		if key.family == langGo {
			byPath[importPathOf(module, key.path)] = key.path
		}
	}
	return byPath
}

func compareNodes(a, b graphNode) int {
	if c := strings.Compare(string(a.family), string(b.family)); c != 0 {
		return c
	}
	return strings.Compare(a.dir, b.dir)
}

func (g *importGraph) importTargets(lang language, dir string, imp importEntry) []graphNode {
	from := lang.family()
	if from == langGo {
		return g.addNodes(from, g.byImportPath[imp.Path])
	}
	module := scannedSpecifier(lang, dir, imp.Path)
	if module == "" {
		return nil
	}
	nodes := g.addNodes(from, g.moduleDir(from, module))
	if from == langPython && imp.Name != "" {
		nodes = append(nodes, g.addNodes(from, g.moduleDir(from, path.Join(module, imp.Name)))...)
	}
	return nodes
}

func (g *importGraph) moduleDir(family language, module string) string {
	if g.dirs[moduleKey{family: family, path: module}] {
		return module
	}
	if g.modules[moduleKey{family: family, path: trimSourceExt(module)}] {
		return path.Dir(module)
	}
	return ""
}

func (g *importGraph) addNodes(family language, dir string) []graphNode {
	if dir == "" || !g.dirs[moduleKey{family: family, path: dir}] {
		return nil
	}
	return []graphNode{{family: family, dir: dir}}
}

func (g *importGraph) reverseDepth(roots []graphNode, limit int) map[graphNode]int {
	depth := make(map[graphNode]int, len(roots))
	frontier := g.seed(roots, depth)
	for hop := 1; hop <= limit && len(frontier) > 0; hop++ {
		frontier = g.expand(frontier, hop, depth)
	}
	return depth
}

func (g *importGraph) candidateDepth(depths map[graphNode]int, f *treeFile) int {
	own := fileNode(f)
	if depth := g.ownImportDepth(depths, f, own); depth > 0 {
		return depth
	}
	return depths[own]
}

func (g *importGraph) ownImportDepth(depths map[graphNode]int, f *treeFile, own graphNode) int {
	depth := 0
	for _, imp := range f.Imports {
		for _, node := range g.importTargets(fileLanguage(f), own.dir, imp) {
			if d, ok := depths[node]; ok {
				depth = nearer(depth, d+1)
			}
		}
	}
	return depth
}

func nearer(depth, next int) int {
	if depth == 0 || next < depth {
		return next
	}
	return depth
}

func (g *importGraph) seed(roots []graphNode, depth map[graphNode]int) []graphNode {
	frontier := make([]graphNode, 0, len(roots))
	for _, root := range roots {
		if _, seen := depth[root]; seen {
			continue
		}
		depth[root] = 0
		frontier = append(frontier, root)
	}
	return frontier
}

func (g *importGraph) expand(frontier []graphNode, hop int, depth map[graphNode]int) []graphNode {
	var next []graphNode
	for _, to := range frontier {
		for _, from := range g.edges[to] {
			if _, seen := depth[from]; seen {
				continue
			}
			depth[from] = hop
			next = append(next, from)
		}
	}
	return next
}
