// Package host runs gui renderers on the surfaces of
// bnema.dev/libnefer/wayland.
//
// It is the bridge between the two libraries: it converts wayland events and
// dmabuf feedback to gui types and gui output back to wayland calls.
// Apart from the mocks package, it is the only one of the module that imports
// wayland, so a program that does not import it builds without any Wayland
// code.
package host
