package dashboard

import (
	"bytes"
	"io"
	"strconv"
)

const escClear = "\x1b[2J"

type painter struct {
	out   io.Writer
	pal   *palette
	front *grid
	buf   bytes.Buffer
}

func (p *painter) invalidate() { p.front = nil }

func (p *painter) paint(back *grid) error {
	p.buf.Reset()
	front := p.front
	if front == nil || front.w != back.w || front.h != back.h {
		front = newGrid(back.w, back.h)
		p.buf.WriteString(escSyncBegin + p.pal[rolePlain] + escClear)
	}
	cur := rolePlain
	for y := range back.h {
		first, last, ok := rowSpan(front, back, y)
		if !ok {
			continue
		}
		if p.buf.Len() == 0 {
			p.buf.WriteString(escSyncBegin)
		}
		cur = p.emitRow(back, y, first, last, cur)
	}
	return p.flush(back, cur)
}

func (p *painter) emitRow(back *grid, y, first, last int, cur role) role {
	p.buf.WriteString("\x1b[" + strconv.Itoa(y+1) + ";" + strconv.Itoa(first+1) + "H")
	for x := first; x <= last; x++ {
		c := back.at(x, y)
		if c.r == 0 {
			continue
		}
		if c.role != cur {
			p.buf.WriteString(p.pal[c.role])
			cur = c.role
		}
		var tmp [cellBytes]byte
		p.buf.Write(c.appendTo(tmp[:0]))
	}
	return cur
}

func (p *painter) flush(back *grid, cur role) error {
	if p.buf.Len() == 0 {
		return nil
	}
	if cur != rolePlain {
		p.buf.WriteString(p.pal[rolePlain])
	}
	p.buf.WriteString(escSyncEnd)
	if _, err := p.out.Write(p.buf.Bytes()); err != nil {
		p.front = nil
		return err //nolint:wrapcheck // the loop reports the terminal write as is
	}
	p.front = back.clone()
	return nil
}

func rowSpan(front, back *grid, y int) (first, last int, ok bool) {
	first, last = -1, -1
	for x := range back.w {
		if front.at(x, y) != back.at(x, y) {
			if first < 0 {
				first = x
			}
			last = x
		}
	}
	if first < 0 {
		return 0, 0, false
	}
	return first, last, true
}

func (g *grid) clone() *grid {
	c := &grid{w: g.w, h: g.h, cells: make([]cell, len(g.cells))}
	copy(c.cells, g.cells)
	return c
}
