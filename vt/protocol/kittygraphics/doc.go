// Package kittygraphics implements the bounded Kitty graphics protocol
// adapter. It parses APC graphics commands independently of terminal text
// state and applies accepted image and placement operations to a graphics
// scene.
//
// Unicode placeholders are not supported: U=1 is ignored and the image is
// placed normally.
//
// When a quota is full, a new image evicts images without a placement, then
// images whose placements are all scrolled off the screen.
//
// Current limits: d=A frees images that were never placed. When placements on
// screen fill a quota, a new image is refused instead of evicting them.
package kittygraphics
