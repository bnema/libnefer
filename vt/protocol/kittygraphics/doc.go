// Package kittygraphics implements the bounded Kitty graphics protocol
// adapter. It parses APC graphics commands independently of terminal text
// state and applies accepted image and placement operations to a graphics
// scene.
//
// Unicode placeholders are not supported: U=1 is ignored and the image is
// placed normally.
//
// Current limits: d=a and d=A also reach placements scrolled off the screen,
// and d=A frees images that were never placed. When placements on screen fill a
// quota, a new image is refused instead of evicting them.
package kittygraphics
