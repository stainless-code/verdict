package dashboard

import "unicode/utf8"

type key uint8

const (
	keyNone key = iota
	keyRune
	keyUp
	keyDown
	keyPgUp
	keyPgDn
	keyHome
	keyEnd
	keyEnter
	keyTab
	keyEscape
	keyBackspace
)

const (
	ctrlD     = 0x04
	ctrlU     = 0x15
	backspace = 0x08
	del       = 0x7f
	csiIntro  = '['
	ss3Intro  = 'O'
	csiTilde  = '~'
)

type keyEvent struct {
	k key
	r rune
}

var csiKeys = map[string]key{
	"A": keyUp, "B": keyDown, "H": keyHome, "F": keyEnd,
	"5~": keyPgUp, "6~": keyPgDn, "1~": keyHome, "4~": keyEnd, "7~": keyHome, "8~": keyEnd,
}

type decoder struct {
	escPending bool
}

func (d *decoder) decode(b []byte) []keyEvent {
	out, b := d.resume(b)
	for len(b) > 0 {
		ev, n := d.next(b)
		b = b[n:]
		if ev.k != keyNone {
			out = append(out, ev)
		}
	}
	return out
}

func (d *decoder) resume(b []byte) ([]keyEvent, []byte) {
	if !d.escPending {
		return nil, b
	}
	d.escPending = false
	if len(b) > 0 && (b[0] == csiIntro || b[0] == ss3Intro) {
		return nil, append([]byte{keyEsc}, b...)
	}
	return []keyEvent{{k: keyEscape}}, b
}

func (d *decoder) next(b []byte) (keyEvent, int) {
	if b[0] == keyEsc {
		return d.escape(b)
	}
	if ev, ok := controlKey(b[0]); ok {
		return ev, 1
	}
	r, n := utf8.DecodeRune(b)
	if r < ' ' {
		return keyEvent{}, n
	}
	return keyEvent{k: keyRune, r: r}, n
}

func controlKey(c byte) (keyEvent, bool) {
	switch c {
	case '\r', '\n':
		return keyEvent{k: keyEnter}, true
	case '\t':
		return keyEvent{k: keyTab}, true
	case del, backspace:
		return keyEvent{k: keyBackspace}, true
	case ctrlD:
		return keyEvent{k: keyPgDn}, true
	case ctrlU:
		return keyEvent{k: keyPgUp}, true
	default:
		return keyEvent{}, false
	}
}

func (d *decoder) escape(b []byte) (keyEvent, int) {
	if len(b) == 1 {
		d.escPending = true
		return keyEvent{}, 1
	}
	if b[1] != csiIntro && b[1] != ss3Intro {
		return keyEvent{k: keyEscape}, 1
	}
	end := sequenceEnd(b)
	if end < 0 {
		return keyEvent{}, len(b)
	}
	return keyEvent{k: csiKeys[string(b[2:end+1])]}, end + 1
}

func sequenceEnd(b []byte) int {
	for i := 2; i < len(b); i++ {
		if b[i] >= '@' && b[i] <= csiTilde {
			return i
		}
	}
	return -1
}
