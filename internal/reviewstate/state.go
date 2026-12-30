// Package reviewstate says which content a review of uncommitted work read, and
// whether HEAD, the index, and the working tree still hold no other.
//
// It works path by path. A path holds an entry: its mode and the id of the
// blob git would commit for it, so line endings, a filter such as git-lfs, and
// core.fileMode count the way they count in a commit. Only entries that differ
// from the base commit are kept.
//
//	place        | must hold, for every path
//	-------------+----------------------------------------------------------
//	HEAD         | the base version, or the version the review read
//	index        | the same; before a gate also what it held at the fetch
//	working tree | what it held at the fetch (a staged review reads none)
//
// A path the review did not select has no version it read, so it may hold the
// base version alone. A staged review also needs the index to hold still what
// it read: nothing else does.
package reviewstate

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/jq"
)

// File is the bundle file that holds a [State], and SourceKey the key of
// source.json that holds its digest.
const (
	File      = "reviewed-state.json"
	SourceKey = "reviewed_state_sha256"
)

// Entries maps a path to its mode and blob id. A path the base has and the
// place does not holds a zero mode.
type Entries map[string]string

// State is what a fetch found, against the base commit.
type State struct {
	Index    Entries `json:"index"`
	Worktree Entries `json:"worktree"`
	Reviewed Entries `json:"reviewed"`
	// Unshown are the reviewed files whose content the diff does not show, each
	// with the reason.
	Unshown Entries `json:"unshown,omitempty"`
	// FromDisk are the reviewed files the diff shows as they are on disk, because
	// a git filter commits something no reader could use.
	FromDisk []string `json:"-"`
}

func (s *State) hide(path, reason string) {
	if s.Unshown == nil {
		s.Unshown = Entries{}
	}
	if s.Unshown[path] == "" {
		s.Unshown[path] = reason
	}
}

// The places git keeps content in.
const (
	Head     = "HEAD"
	Index    = "the index"
	Worktree = "the working tree"
)

// Problem is one path that keeps a review from counting.
type Problem struct {
	Place, Path string
	// Lost is a staged review's path that the index holds no longer.
	Lost bool
}

// Rule is what a check asks for beyond the table above.
type Rule struct {
	// Staged is a review of the index, which reads no working tree.
	Staged bool
	// Gate refuses what the index held unread at the fetch already: the next
	// commit would take it.
	Gate bool
}

// Compare lists what want does not allow, in a stable order: HEAD, the index,
// then the working tree. What a commit changed is in all three, and is best
// told of HEAD.
func (r Rule) Compare(want, now *State, head Entries) []Problem {
	var out []Problem
	out = append(out, unread(Head, head, func(path, entry string) bool { return entry == want.Reviewed[path] })...)
	out = append(out, unread(Index, now.Index, func(path, entry string) bool { return r.indexMayHold(want, path, entry) })...)
	out = append(out, r.lost(want, now)...)
	if !r.Staged {
		for _, path := range changed(want.Worktree, now.Worktree) {
			out = append(out, Problem{Place: Worktree, Path: path})
		}
	}
	return out
}

func unread(place string, entries Entries, allowed func(path, entry string) bool) []Problem {
	var out []Problem
	for _, path := range slices.Sorted(maps.Keys(entries)) {
		if !allowed(path, entries[path]) {
			out = append(out, Problem{Place: place, Path: path})
		}
	}
	return out
}

func (r Rule) indexMayHold(want *State, path, entry string) bool {
	return entry == want.Reviewed[path] || !r.Gate && entry == want.Index[path]
}

func (r Rule) lost(want, now *State) []Problem {
	var out []Problem
	for _, path := range slices.Sorted(maps.Keys(want.Reviewed)) {
		if _, held := now.Index[path]; r.Staged && !held {
			out = append(out, Problem{Place: Index, Path: path, Lost: true})
		}
	}
	return out
}

// Unread lists the paths the index holds at the fetch in a version the review
// does not read.
func (s *State) Unread() []string {
	var out []string
	for _, problem := range unread(Index, s.Index, func(path, entry string) bool { return entry == s.Reviewed[path] }) {
		out = append(out, problem.Path)
	}
	return out
}

// Equal reports whether both hold the same.
func (s *State) Equal(other *State) bool {
	return maps.Equal(s.Index, other.Index) && maps.Equal(s.Worktree, other.Worktree) &&
		maps.Equal(s.Reviewed, other.Reviewed) && maps.Equal(s.Unshown, other.Unshown)
}

// Changed lists what the checkout changed at the fetch, whatever the review
// selected of it: the index for a staged review, else the working tree. A
// submodule's own uncommitted work is not in it, because no diff shows that.
func (s *State) Changed(staged bool) []string {
	place := s.Worktree
	if staged {
		place = s.Index
	}
	return slices.DeleteFunc(slices.Sorted(maps.Keys(place)), func(path string) bool {
		return place[path] == strings.TrimPrefix(dirtyLink, " ") || contenttree.HasPathPrefixFold(path, stateDir)
	})
}

func changed(a, b Entries) []string {
	paths := map[string]bool{}
	for path := range a {
		paths[path] = a[path] != b[path]
	}
	for path := range b {
		paths[path] = a[path] != b[path]
	}
	maps.DeleteFunc(paths, func(_ string, differs bool) bool { return !differs })
	return slices.Sorted(maps.Keys(paths))
}

// MarshalJSON writes each path as a quoted Go string, because a path need not
// be UTF-8 and JSON is.
func (e Entries) MarshalJSON() ([]byte, error) {
	quoted := make(map[string]string, len(e))
	for path, entry := range e {
		quoted[strconv.QuoteToASCII(path)] = entry
	}
	return jq.Marshal(quoted) //nolint:wrapcheck // json.Marshaler contract
}

// UnmarshalJSON reads what MarshalJSON writes.
func (e *Entries) UnmarshalJSON(raw []byte) error {
	var quoted map[string]string
	if err := json.Unmarshal(raw, &quoted); err != nil {
		return jq.Sealed("read the entries", err)
	}
	*e = make(Entries, len(quoted))
	for name, entry := range quoted {
		path, err := strconv.Unquote(name)
		if err != nil {
			return jq.Sealed("read the path "+name, err)
		}
		(*e)[path] = entry
	}
	return nil
}
