// Package gui hosts NeferGUI renderers on the surfaces of
// bnema.dev/libnefer/wayland.
//
// It is the bridge between the two libraries: it converts wayland events
// and dmabuf feedback to NeferGUI types and NeferGUI output back to
// wayland calls. It is the only package of the NeferGUI module that imports
// wayland, so a program that does not import it builds without any Wayland
// code.
package gui
