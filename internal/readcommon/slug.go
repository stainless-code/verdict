package readcommon

import "strings"

// Slugify lowercases, collapses non-alnum runs to one dash, trims
// leading/trailing dashes, and keeps the first 65 characters. The trimmed
// form is the contract on every platform, so a slug of only dashes
// sanitizes to nothing and refuses.
func Slugify(s string) string {
	lower := ASCIILower(s)
	var sb strings.Builder
	sb.Grow(len(lower))
	dash := false
	for i := range len(lower) {
		dash = appendSlugByte(&sb, lower[i], dash)
	}
	slug := strings.Trim(sb.String(), "-")
	if len(slug) > maxSlugLen {
		slug = slug[:maxSlugLen]
	}
	return slug
}

func appendSlugByte(sb *strings.Builder, c byte, dash bool) bool {
	if isSlugChar(c) {
		sb.WriteByte(c)
		return false
	}
	if !dash {
		sb.WriteByte('-')
		return true
	}
	return dash
}

func isSlugChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
}

const maxSlugLen = 65
