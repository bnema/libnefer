// Package examples holds gui example programs (demo, layer, lock) and the
// headless tests of layer and lock. It is a separate module: the programs use
// wayland for the window and gui/host to draw on it, and gui itself
// imports no Wayland code. The layer program also shows the input region:
// gui's input rectangles become the Wayland input region, so pointer input
// outside the button passes through the surface.
package examples
