// Package sig holds the finding signature derivation shared by every verb.
//
// Signatures are sig_version "1": the SHA-1 hex of the key with every
// whitespace run squashed to one space and leading/trailing spaces stripped.
// This is a wire-compatibility identifier, not a security boundary: finding
// sigs must stay stable so existing stores keep
// merging. FIPS-only environments are unsupported for this path (SHA-1 fails
// at runtime under GODEBUG=fips140=only); a sig_version "2" on SHA-256 with
// migration is the documented alternative, out of scope here.
package sig

import (
	"cmp"
	"crypto/sha1" //nolint:gosec // wire-compat identifiers (sig_version "1"), not a security boundary.
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
)

func isASCIISpace(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\v', '\f', '\r':
		return true
	default:
		return false
	}
}

func squashASCII(key string) string {
	var sb strings.Builder
	sb.Grow(len(key))
	space := false
	for i := range len(key) {
		if isASCIISpace(key[i]) {
			if !space {
				sb.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		sb.WriteByte(key[i])
	}
	return sb.String()
}

// Of renders the sig_version "1" signature for key, the
// sig_of (printf without trailing newline, tr -s '[:space:]' in the C
// locale, sed edge trim, shasum -a 1).
func Of(key string) string {
	squashed := squashASCII(key)
	squashed = trimSpaces(squashed)
	sum := sha1.Sum([]byte(squashed)) //nolint:gosec // wire-compat identifiers, see package doc.
	return hex.EncodeToString(sum[:])
}

// Sum renders the raw SHA-1 hex of data with no squashing, mirroring the
// `printf '%s' "$payload" | shasum -a 1` form for the post verb's
// payload hash and double-post marker. It lives in this wire-compat package
// (not a security boundary) so the depguard exception stays confined here.
func Sum(data []byte) string {
	sum := sha1.Sum(data) //nolint:gosec // wire-compat identifiers, see package doc.
	return hex.EncodeToString(sum[:])
}

func trimSpaces(s string) string {
	start := 0
	for start < len(s) && s[start] == ' ' {
		start++
	}
	end := len(s)
	for end > start && s[end-1] == ' ' {
		end--
	}
	return s[start:end]
}

// Row is a finding as a review gives it: the signature of its words, and where.
type Row struct {
	Words, Side string
	Line        int
}

// Names gives every row of one review a name. The same words about one place
// are one finding. About several places they are several: the first of them, by
// line, is named by the words alone and the others by words and place. The
// order of the rows makes no difference.
func Names(rows []Row) []string {
	first := make(map[string]Row, len(rows))
	for _, row := range rows {
		if held, seen := first[row.Words]; !seen || row.before(held) {
			first[row.Words] = row
		}
	}
	names := make([]string, len(rows))
	for i, row := range rows {
		names[i] = row.Words
		if row != first[row.Words] {
			names[i] = Another(row.Words, row.Side, strconv.Itoa(row.Line))
		}
	}
	return names
}

// Another names a finding whose words another one has already.
func Another(words string, where ...string) string {
	return Of(strings.Join(slices.Concat([]string{words}, where), "\n"))
}

func (r Row) before(o Row) bool {
	return cmp.Or(cmp.Compare(r.Line, o.Line), strings.Compare(r.Side, o.Side)) < 0
}

// Finding derives an identity after the caller has prepared the stored claim.
func Finding(path, heading, body string) string {
	return Of(path + "\n" + heading + "\n" + body)
}
