// Package text makes untrusted text safe to show to a person who is deciding
// something. It depends only on the standard library.
package text

import (
	"fmt"
	"strings"
	"unicode"
)

// Deceptive reports whether r is invisible, reorders text, or breaks lines in a
// way that is not shown, so that text containing it can read differently from
// what it is.
func Deceptive(r rune) bool {
	switch {
	case r == '\n' || r == '\t':
		return false
	case unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp,
		unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point):
		return true
	}
	// The tag block, including its unassigned parts.
	return r >= 0xE0000 && r <= 0xE0FFF
}

// Reveal replaces every deceptive rune with a visible escape such as \u{200B}.
func Reveal(s string) string {
	var out strings.Builder
	for _, r := range s {
		if Deceptive(r) {
			fmt.Fprintf(&out, `\u{%04X}`, r)
			continue
		}
		out.WriteRune(r)
	}
	return out.String()
}
