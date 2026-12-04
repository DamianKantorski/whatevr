package vaxis

import (
	"os"
	"strconv"
	"strings"

	"go.rockorager.dev/vaxis/log"
)

func (vx *Vaxis) applyQuirks() {
	if KittyOnlyBuild || vx.kittyOnly {
		// nothing to work around: the terminal is known, and every
		// escape hatch below exists to describe one that is not.
		return
	}
	id := string(vx.termID)
	switch {
	case strings.HasPrefix(id, "kitty"):
		log.Debug("kitty identified. applying quirks")
		vx.caps.noZWJ = true
		// The explicit width probe is a single round trip on a 50ms
		// timeout, and losing it means we stop pinning cell widths and
		// start disagreeing with kitty about complex scripts. kitty has
		// had the text sizing protocol since 0.40, so just say so.
		// Same round trip, same version: 0.40 is where both the width key
		// and the scale key landed.
		if atLeastKitty(id, 0, 40) {
			vx.caps.explicitWidth = true
			vx.caps.textScale = true
		}
	case id == "tmux 3.4":
		// tmux 3.4 has unicode support, but doesn't advertise via 2027
		vx.caps.unicodeCore = true

	}

	if !vx.caps.osc8 {
		switch {
		case strings.HasPrefix(id, "kitty"),
			strings.HasPrefix(id, "foot("),
			strings.HasPrefix(id, "WezTerm "),
			strings.HasPrefix(id, "ghostty "),
			strings.HasPrefix(id, "alacritty("),
			strings.HasPrefix(id, "contour "),
			strings.HasPrefix(id, "mintty "),
			strings.HasPrefix(id, "rio "),
			strings.HasPrefix(id, "tmux "),
			strings.HasPrefix(id, "iTerm2 "),
			strings.Contains(id, "VTE"):
			vx.caps.osc8 = true
		default:
			switch os.Getenv("TERM") {
			case "foot", "foot-extra", "xterm-kitty",
				"alacritty", "contour", "wezterm",
				"ghostty", "rio", "mintty":
				vx.caps.osc8 = true
			}
		}
	}

	if os.Getenv("ASCIINEMA_REC") != "" {
		// Asciinema doesn't support any advanced image protocols
		vx.graphicsProtocol = halfBlock
	}
	if os.Getenv("VAXIS_FORCE_LEGACY_SGR") != "" {
		sgrParamSeparator = ';'
		fgIndexSet = strings.ReplaceAll(fgIndexSet, ":", ";")
		fgRGBSet = strings.ReplaceAll(fgRGBSet, ":", ";")
		bgIndexSet = strings.ReplaceAll(bgIndexSet, ":", ";")
		bgRGBSet = strings.ReplaceAll(bgRGBSet, ":", ";")
	}
	if os.Getenv("VAXIS_FORCE_WCWIDTH") != "" {
		vx.caps.unicodeCore = false
		vx.caps.explicitWidth = false
	}
	if os.Getenv("VAXIS_FORCE_UNICODE") != "" {
		vx.caps.unicodeCore = true
	}
	if os.Getenv("VAXIS_FORCE_NOZWJ") != "" {
		vx.caps.noZWJ = true
		vx.caps.explicitWidth = false
	}
	if os.Getenv("VAXIS_DISABLE_NOZWJ") != "" {
		vx.caps.noZWJ = false
	}
	if os.Getenv("VAXIS_FORCE_XTWINOPS") != "" {
		vx.xtwinops = true
	}
	vx.normaliseTextSizing()
}

// atLeastKitty reports whether a "kitty(x.y.z)" terminal id is at least
// major.minor. An unparseable id counts as too old.
func atLeastKitty(id string, major int, minor int) bool {
	lo := strings.IndexByte(id, '(')
	hi := strings.LastIndexByte(id, ')')
	if lo < 0 || hi < lo {
		return false
	}
	parts := strings.Split(id[lo+1:hi], ".")
	if len(parts) < 2 {
		return false
	}
	gotMajor, err := strconv.Atoi(parts[0])
	if err != nil {
		return false
	}
	gotMinor, err := strconv.Atoi(parts[1])
	if err != nil {
		return false
	}
	if gotMajor != major {
		return gotMajor > major
	}
	return gotMinor >= minor
}

// normaliseTextSizing keeps the two OSC 66 capabilities coherent. textScale
// implies explicitWidth, so a quirk that turned the width key off has to take
// the scale key with it; the alternative is a state that cannot happen being
// reachable anyway.
func (vx *Vaxis) normaliseTextSizing() {
	if !vx.caps.explicitWidth {
		vx.caps.textScale = false
	}
}
