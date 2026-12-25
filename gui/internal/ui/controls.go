package ui

import (
	"bnema.dev/libnefer/gui/internal/edit"
	"fmt"
	"strconv"
	"strings"
)

// Control event values are immutable snapshots; querying them never consumes events.
type ButtonEvent struct{ activated bool }

// Activated reports a click released on the control, or Enter/Space while it
// is focused.
func (e ButtonEvent) Activated() bool { return e.activated }

type EditEvent struct{ changed, submitted bool }

// Changed reports that the bound string changed, undo and redo included.
func (e EditEvent) Changed() bool { return e.changed }

// Submitted reports Enter in an Input, or Ctrl+Enter in a Textarea. Key
// repeat and keys pressed while an input method composes do not submit.
func (e EditEvent) Submitted() bool { return e.submitted }

type ChangeEvent struct{ changed bool }

// Changed reports that the bound value changed this frame.
func (e ChangeEvent) Changed() bool { return e.changed }

// Button adds a push button labelled label.
func (n Node) Button(label string, options ...ButtonOption) ButtonEvent {
	child := n.buttonLike("button", "button", label, options)
	return ButtonEvent{activated: activated(child)}
}

func (n Node) buttonLike(typ, role, label string, options []ButtonOption) Node {
	child := childOf(n, typ, role, options)
	if !child.valid() {
		return child
	}
	child.element.text = label
	return child
}

func activated(child Node) bool {
	if !child.valid() || child.element.disabled {
		return false
	}
	for _, input := range child.element.events {
		if input.Kind == "activate" {
			return true
		}
	}
	return false
}

// Input adds a single-line editor bound to *value. label is not painted: add a
// Text for a visible label. The editor has word moves and deletes (Ctrl),
// double-click word selection, clipboard (Ctrl+C, X, V: UTF-8, at most 1 MiB,
// through RendererConfig.Clipboard) and undo (Ctrl+Z; Ctrl+Shift+Z or Ctrl+Y
// redoes; at most 200 steps and 1 MiB). Changing *value outside the editor
// clears the history. Left and Right move in logical, not visual, order.
// Escape reaches Frame.Keys unless it closes a layer or an input method is
// composing.
func (n Node) Input(label string, value *string, options ...EditOption) EditEvent {
	return n.editControl("input", label, value, options)
}

// Textarea is a multi-line, wrapping Input. Enter adds a line and Ctrl+Enter
// submits. Without a CSS height it grows from min-height to max-height, then
// scrolls; overflow-y: auto adds the wheel and a scrollbar.
func (n Node) Textarea(label string, value *string, options ...EditOption) EditEvent {
	return n.editControl("textarea", label, value, options)
}
func (n Node) editControl(typ, label string, value *string, options []EditOption) EditEvent {
	child := childOf(n, typ, "textbox", options)
	if !child.valid() {
		return EditEvent{}
	}
	child.element.text = label
	var ev EditEvent
	if value == nil {
		return ev
	}
	id := idKey(child.element.identity)
	editor := child.frame.edits[id]
	if editor == nil {
		editor = &edit.State{}
		editor.Sync(*value)
		editor.Move(len(editor.Value), false)
		child.frame.edits[id] = editor
	}
	if editor.Value != *value {
		editor.Sync(*value)
	}
	if child.element.password && !editor.NoHistory {
		editor.ClearHistory()
	}
	editor.NoHistory = child.element.password
	if !child.element.disabled {
		for _, input := range child.element.events {
			switch input.Kind {
			case "edit-pointer", "edit-word":
				editor.PreferredXValid = false
				place := newEditorGeometry(editor, resultByID(child.frame.layout.Tree, id), child.frame.layout.Display, child.element.password).nearest(input.X, input.Y)
				if input.Kind == "edit-word" {
					start, end := editor.WordAt(place)
					editor.Select(start, end)
				} else {
					editor.Move(place, input.Shift)
				}
			case "text":
				editor.PreferredXValid = false
				ev.changed = editor.Insert(input.Text) || ev.changed
			case "edit-key":
				if (input.Text == "up" || input.Text == "down") && typ == "textarea" {
					moveVisualLine(editor, resultByID(child.frame.layout.Tree, id), child.frame.layout.Display, child.element.password, input.Text == "down", input.Shift)
				} else {
					editor.PreferredXValid = false
					if input.Ctrl && input.Text == "v" && child.frame.owner != nil {
						if async, ok := child.frame.clipboard.(edit.AsyncClipboard); ok {
							if err := child.frame.owner.startPaste(async, child.element.identity); err != nil && debugDiagnostics {
								child.frame.diagnostics = append(child.frame.diagnostics, fmt.Sprintf("paste: %v", err))
							}
							break
						}
					}
					ev.changed = editKey(editor, input, child.frame.clipboard, child.element.password) || ev.changed
				}
			case "paste-result":
				changed, err := editor.PasteAsync([]byte(input.Text), input.Err)
				if err != nil && debugDiagnostics {
					child.frame.diagnostics = append(child.frame.diagnostics, fmt.Sprintf("paste: %v", err))
				}
				ev.changed = changed || ev.changed
			case "undo", "redo":
				if editor.Preedit != "" {
					break
				}
				editor.PreferredXValid = false
				if input.Kind == "undo" {
					ev.changed = editor.Undo() || ev.changed
				} else {
					ev.changed = editor.Redo() || ev.changed
				}
			case "ime-done":
				ev.changed = editor.Done(input.IME) || ev.changed
			case "submit":
				ev.submitted = true
			}
		}
	}
	*value = editor.Value
	if child.element.password {
		child.element.text = editor.Mask()
	} else {
		child.element.text = editor.Value
	}
	// The composition is projected into the display list at the cursor;
	// it never enters the bound model before IME commit.
	if ev.changed {
		editor.Surround(child.frame.ime, child.element.password)
	}
	return ev
}
func editKey(s *edit.State, ev inputEvent, clipboard edit.Clipboard, password bool) bool {
	name := strings.ToLower(ev.Text)
	if ev.Ctrl {
		switch name {
		case "a":
			s.Select(0, len(s.Value))
			return false
		case "c":
			_ = s.Copy(clipboard, password)
			return false
		case "x":
			changed, _ := s.Cut(clipboard, password)
			return changed
		case "v":
			changed, _ := s.Paste(clipboard)
			return changed
		case "left":
			s.Move(s.WordLeft(), ev.Shift)
			return false
		case "right":
			s.Move(s.WordRight(), ev.Shift)
			return false
		case "backspace":
			return s.Delete(true, true)
		case "delete":
			return s.Delete(false, true)
		}
	}
	switch name {
	case "left":
		s.Left(ev.Shift)
	case "right":
		s.Right(ev.Shift)
	case "home":
		s.Move(0, ev.Shift)
	case "end":
		s.Move(len(s.Value), ev.Shift)
	case "backspace":
		return s.Delete(true, false)
	case "delete":
		return s.Delete(false, false)
	}
	return false
}

// Checkbox adds a box that toggles *value on a click, Enter or Space. The box
// is painted in the left padding, in accent-color when checked. A nil value
// makes it inert.
func (n Node) Checkbox(label string, value *bool, options ...ButtonOption) ChangeEvent {
	child := n.buttonLike("checkbox", "checkbox", label, options)
	if child.valid() && value != nil {
		child.element.checked = *value
	}
	if activated(child) && value != nil {
		*value = !*value
		child.element.checked = *value
		return ChangeEvent{true}
	}
	return ChangeEvent{}
}

// Text shows text, wrapped unless the CSS says white-space: nowrap.
func (n Node) Text(text string, options ...ContainerOption) {
	child := n.child("text", "", options)
	if child.valid() {
		child.element.text = text
	}
}

// Heading shows text as a heading element, of level 2 unless Level is given.
func (n Node) Heading(text string, options ...HeadingOption) {
	child := childOf(n, "heading", "heading", options)
	if !child.valid() {
		return
	}
	child.element.text = text
	if child.element.level == 0 {
		child.element.level = 2
	}
}

// TextInt shows prefix followed by v in decimal without fmt boxing. A prefix
// up to 76 bytes is built in a stack buffer, so the only allocation is the
// final string; a longer prefix costs one more.
func (n Node) TextInt(prefix string, v int64, options ...ContainerOption) {
	child := n.child("text", "", options)
	if !child.valid() {
		return
	}
	var stack [96]byte
	buf := append(stack[:0], prefix...) // grows on the heap for a long prefix
	buf = strconv.AppendInt(buf, v, 10)
	child.element.text = string(buf)
}

// maskBullets backs Masked for common counts without allocating.
var maskBullets = strings.Repeat("•", 256)

// Masked shows count bullet glyphs and stores no value, for a secret held
// outside the view (a password field fed from an external buffer). A negative
// count shows nothing.
func (n Node) Masked(count int, options ...ContainerOption) {
	child := n.child("text", "", options)
	if !child.valid() || count <= 0 {
		return
	}
	if count <= 256 {
		child.element.text = maskBullets[:count*len("•")]
		return
	}
	child.element.text = strings.Repeat("•", count)
}
