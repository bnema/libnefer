// Package examples holds NeferGUI example programs (demo, layer, lock) and the
// headless tests of layer and lock. It is a separate module: the programs use
// wayland for the window and gui/host to draw on it, and NeferGUI itself
// imports no Wayland code. The layer program also shows the input region:
// NeferGUI's input rectangles become the Wayland input region, so pointer input
// outside the button passes through the surface.
package examples
