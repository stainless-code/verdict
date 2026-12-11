package dashboard

import "github.com/stainless-code/verdict/internal/core"

type role uint8

const (
	rolePlain role = iota
	roleTitle
	roleMuted
	roleBorder
	roleTab
	roleOK
	roleWarn
	roleBad
	roleSel
	roleAdd
	roleDel
	roleCount
)

const (
	sgrReset   = "\x1b[0m"
	sgrBold    = "\x1b[0;1m"
	sgrTab     = "\x1b[0;1;7m"
	sgrReverse = "\x1b[0;7m"
)

type palette [roleCount]string

var paletteANSI = palette{
	rolePlain:  sgrReset,
	roleTitle:  sgrBold,
	roleMuted:  "\x1b[0;90m",
	roleBorder: "\x1b[0;90m",
	roleTab:    sgrTab,
	roleOK:     "\x1b[0;32m",
	roleWarn:   "\x1b[0;33m",
	roleBad:    "\x1b[0;1;31m",
	roleSel:    sgrReverse,
	roleAdd:    "\x1b[0;32m",
	roleDel:    "\x1b[0;31m",
}

var paletteMono = palette{
	rolePlain:  sgrReset,
	roleTitle:  sgrBold,
	roleMuted:  "\x1b[0;2m",
	roleBorder: "\x1b[0;2m",
	roleTab:    sgrTab,
	roleOK:     sgrReset,
	roleWarn:   sgrBold,
	roleBad:    "\x1b[0;1;4m",
	roleSel:    sgrReverse,
	roleAdd:    sgrReset,
	roleDel:    sgrReset,
}

type charset struct {
	rule     rune
	ellipsis rune
	unknown  rune
	sep      rune
	rungOn   rune
	rungOff  rune
	verified rune
	mark     rune
}

var (
	charsetUnicode = charset{
		rule: '─', ellipsis: '…', unknown: '—', sep: '·',
		rungOn: '▮', rungOff: '▯', verified: '✓', mark: '▸',
	}
	charsetASCII = charset{
		rule: '-', ellipsis: '~', unknown: '-', sep: '|',
		rungOn: '#', rungOff: '.', verified: '+', mark: '>',
	}
)

type look struct {
	pal *palette
	cs  charset
}

func pickLook(color, term string) look {
	if term == "dumb" {
		return look{pal: &paletteMono, cs: charsetASCII}
	}
	if color == core.ColorNever {
		return look{pal: &paletteMono, cs: charsetUnicode}
	}
	return look{pal: &paletteANSI, cs: charsetUnicode}
}
