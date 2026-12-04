package vaxis

// Segment represents text segment
type Segment struct {
	// Text is the value of the text segment
	Text  string
	Style Style
	// Size is the OSC 66 text sizing for this segment, zero for ordinary
	// text. Only [Window.PrintScaled] reads it.
	Size TextSize
}
