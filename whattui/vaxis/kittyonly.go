//go:build kittyonly

package vaxis

// KittyOnlyBuild reports whether this binary was built with the kittyonly
// tag. It is a constant so the compatibility branches fold away at compile
// time; without the tag, [Options.KittyOnly] switches the same paths at
// runtime instead.
const KittyOnlyBuild = true
