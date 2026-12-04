package vaxis

import (
	"strings"

	"github.com/rockorager/go-uucode"
)

type graphemeWidthMethod int

const (
	wcwidth graphemeWidthMethod = iota
	noZWJ                       // we do unicodeStd but not if there is a ZWJ
	unicodeStd
)

func gwidth(s string, method graphemeWidthMethod) int {
	switch method {
	case noZWJ:
		s = strings.ReplaceAll(s, "\u200D", "")
		return uucode.StringWidth(s)
	case unicodeStd:
		return uucode.StringWidth(s)
	default:
		total := 0
		for _, r := range s {
			if r >= 0xFE00 && r <= 0xFE0F {
				// Variation Selectors 1 - 16
				continue
			}
			if r >= 0xE0100 && r <= 0xE01EF {
				// Variation Selectors 17-256
				continue
			}
			total += uucode.RuneWidth(r)
		}
		return total
	}
}

// isASCII reports whether s is made only of ascii bytes. Those are the only
// graphemes every terminal is guaranteed to measure the way we do, so they are
// the only ones we write without pinning their width.
func isASCII(s string) bool {
	for i := 0; i < len(s); i += 1 {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}
