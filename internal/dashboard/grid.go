package dashboard

import (
	"strings"
	"unicode/utf8"

	"github.com/stainless-code/verdict/internal/untrusted"
)

const maxMarks = 2

type cell struct {
	marks [maxMarks]rune
	r     rune
	role  role
}

const cellBytes = utf8.UTFMax * (1 + maxMarks)

func (c *cell) appendTo(b []byte) []byte {
	b = utf8.AppendRune(b, c.r)
	for _, m := range c.marks {
		if m != 0 {
			b = utf8.AppendRune(b, m)
		}
	}
	return b
}

var blank = cell{r: ' '}

type grid struct {
	cells []cell
	w, h  int
}

func newGrid(w, h int) *grid {
	g := &grid{w: w, h: h, cells: make([]cell, w*h)}
	for i := range g.cells {
		g.cells[i] = blank
	}
	return g
}

func (g *grid) at(x, y int) cell { return g.cells[y*g.w+x] }

func (g *grid) text(x, y, limit int, s string, rl role, cs charset) int {
	if y < 0 || y >= g.h || x < 0 || x >= g.w {
		return 0
	}
	s = strings.ReplaceAll(untrusted.Flatten(s), "\n", " ")
	row := g.cells[y*g.w : (y+1)*g.w]
	col := place(row, x, truncate(s, min(limit, g.w-x), cs.ellipsis), rl)
	mendWide(row, x, col)
	return col - x
}

func place(row []cell, x int, s string, rl role) int {
	col, base := x, -1
	for _, r := range s {
		w := runeWidth(r)
		if w == 0 {
			attachMark(row, base, r)
			continue
		}
		base = col
		row[col] = cell{r: r, role: rl}
		if w == 2 {
			row[col+1] = cell{role: rl}
		}
		col += w
	}
	return col
}

func attachMark(row []cell, base int, r rune) {
	if base < 0 {
		return
	}
	for i, m := range row[base].marks {
		if m == 0 {
			row[base].marks[i] = r
			return
		}
	}
}

func mendWide(row []cell, x, end int) {
	if end == x {
		return
	}
	if x > 0 && row[x-1].r != 0 && runeWidth(row[x-1].r) == 2 {
		row[x-1] = blank
	}
	if end < len(row) && row[end].r == 0 {
		row[end] = blank
	}
}

func (g *grid) right(y int, s string, rl role, cs charset) {
	w := min(stringWidth(s), g.w-1)
	g.text(g.w-1-w, y, w, s, rl, cs)
}

func (g *grid) rule(y int, cs charset) {
	for x := range g.w {
		g.cells[y*g.w+x] = cell{r: cs.rule, role: roleBorder}
	}
}

func (g *grid) lines() string {
	var sb strings.Builder
	for y := range g.h {
		var line strings.Builder
		for x := range g.w {
			if c := g.at(x, y); c.r != 0 {
				var tmp [cellBytes]byte
				line.Write(c.appendTo(tmp[:0]))
			}
		}
		sb.WriteString(strings.TrimRight(line.String(), " "))
		sb.WriteByte('\n')
	}
	return sb.String()
}
