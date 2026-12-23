module bnema.dev/libnefer/gui/examples

go 1.27

// The examples always build against the NeferGUI code next to them.
replace bnema.dev/libnefer/gui => ../

require (
	bnema.dev/libnefer/gui v0.18.5
	bnema.dev/neferclient v0.9.0
)

require (
	bnema.dev/go-wayland-bindings v0.2.0 // indirect
	bnema.dev/nefergui v0.18.5 // indirect
	bnema.dev/purego v0.13.0-bnema.4 // indirect
	bnema.dev/purego-vulkan v0.8.0 // indirect
	bnema.dev/purego-xkbcommon v0.3.0 // indirect
	bnema.dev/wlturbo v0.7.0 // indirect
	github.com/go-text/typesetting v0.3.5 // indirect
	golang.org/x/image v0.49.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)
