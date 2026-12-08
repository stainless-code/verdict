package hunks

import "strings"

// Block is one hunk as its two sides: the line each starts at (1-based) and
// its lines, newline included except where the file ends without one.
type Block struct {
	Old      []string
	New      []string
	OldStart int
	NewStart int
}

// Blocks reads one file section's hunks, refusing a hunk whose body is not
// what its header counts.
func Blocks(section string) ([]Block, error) {
	_, parsed, err := parseSection(section)
	if err != nil {
		return nil, err
	}
	out := make([]Block, 0, len(parsed))
	for i := range parsed {
		first := &parsed[i].lines[0]
		block := Block{OldStart: first.oldAt, NewStart: first.newAt}
		for j := range parsed[i].lines {
			line := &parsed[i].lines[j]
			block.add(lineContent(line.text), line.oldLen > 0, line.newLen > 0)
		}
		out = append(out, block)
	}
	return out, nil
}

func (b *Block) add(content string, old, changed bool) {
	if old {
		b.Old = append(b.Old, content)
	}
	if changed {
		b.New = append(b.New, content)
	}
}

// lineContent is a body line without its side marker. A `\` marker after it
// says the file has no newline there.
func lineContent(text string) string {
	line, rest, _ := strings.Cut(text, newline)
	if line != "" {
		line = line[1:]
	}
	if strings.HasPrefix(rest, `\`) {
		return line
	}
	return line + newline
}
