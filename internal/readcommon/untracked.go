package readcommon

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/jq"
)

// UntrackedArgs lists the files git does not know yet, of the whole repository
// and not only below the current directory.
var UntrackedArgs = []string{"ls-files", "--others", "--exclude-standard", "--full-name", ":/"}

// FieldUntracked is the source.json field a fetch names those files in.
const FieldUntracked = "untracked"

const (
	untrackedStored = 20
	untrackedNamed  = 3
)

// UntrackedPaths reads what [UntrackedArgs] printed, less verdict's own files:
// those in the .verdict folder of the root, and in no other.
func UntrackedPaths(stdout string) []string {
	var kept []string
	for line := range strings.Lines(stdout) {
		line = strings.TrimRight(line, "\r\n")
		if line == "" || strings.HasPrefix(strings.TrimPrefix(line, `"`), ".verdict/") {
			continue
		}
		if strings.TrimSpace(line) != line {
			line = strconv.Quote(line)
		}
		kept = append(kept, line)
	}
	return kept
}

// UntrackedRecord is what source.json keeps of the files a fetch left out.
func UntrackedRecord(paths []string) *jq.Obj {
	return jq.NewObj("total", len(paths), "paths", paths[:min(len(paths), untrackedStored)])
}

// UntrackedNote says which untracked files the review of dir did not see, empty
// when the fetch found none, or was made by a version that did not say.
func UntrackedNote(dir string) string {
	raw, _ := jsonFieldAt(dir+"/source.json", FieldUntracked)
	stored, _ := jq.AsMap(raw)
	total, _ := jq.IntOf(stored["total"])
	var paths []string
	for _, path := range jq.Elements(stored["paths"]) {
		paths = append(paths, jq.StrOf(path))
	}
	if total <= 0 || len(paths) == 0 {
		return ""
	}
	named := paths[:min(len(paths), untrackedNamed)]
	note := fmt.Sprintf("%d untracked files were not reviewed: %s", total, strings.Join(named, ", "))
	if total == 1 {
		note = "1 untracked file was not reviewed: " + named[0]
	}
	if more := total - len(named); more > 0 {
		note += fmt.Sprintf(" and %d more", more)
	}
	return note
}
