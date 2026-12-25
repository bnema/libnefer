package browser

import _ "embed"

//go:embed terminal.js
var javascript string

// JavaScript returns the static dependency-free browser runtime. It defines
// VevTerminal.mount(element, {label, send}), which returns a terminal whose
// apply method takes a decoded html.Update and whose applyAll merges a queue
// of them. The mount limit maxTextBytes must hold the widest row.
func JavaScript() string { return javascript }
