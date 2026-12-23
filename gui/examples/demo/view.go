package main

import (
	"fmt"
	"time"

	"bnema.dev/libnefer/gui"
)

type Model struct {
	Page, Name, Status string
	Notes              string
	NewPending         bool
	DarkMode           bool
	About              bool
	Density            string
	Volume             float64
	Tab                string
	WordWrap           bool
	FontSize           float64
	SaveUntil          time.Time // a fake save runs until then; zero when idle
	Saved              bool      // the "saved" alert is shown
	EditorWidth        float64   // editor pane width; the inspector takes the rest
	Files              gui.Selection
	Folders            [len(folders)]bool // expanded state per folder
	Data               dataSet
}

// sidebarFile is a sidebar tree leaf: page opens a demo page; an empty page
// is a sample document that only reports in the status bar.
type sidebarFile struct{ label, value, page string }

var folders = [...]struct {
	label, value string
	files        []sidebarFile
}{
	{"Documents", "documents", []sidebarFile{
		{"Untitled.txt", "home", "home"},
		{"notes.txt", "notes.txt", ""},
		{"todo.md", "todo.md", ""},
	}},
	{"Workspace", "workspace", []sidebarFile{
		{"Files table", "data", "data"},
		{"Preferences", "settings", "settings"},
	}},
}

// sidebarTree draws the folders and files; Activated opens the item, and a
// plain click on a page item opens its page.
func sidebarTree(parent gui.Node, m *Model) {
	tree, ev := parent.Tree(&m.Files, gui.Key("files"), gui.Class("files"))
	for i := range folders {
		f := &folders[i]
		group, branch := tree.TreeBranch(f.label, f.value, m.Folders[i])
		if branch.Toggled() {
			m.Folders[i] = !m.Folders[i]
		}
		if !m.Folders[i] {
			continue
		}
		for _, file := range f.files {
			group.TreeItem(file.label, file.value)
		}
	}
	if v, ok := ev.Activated(); ok {
		m.openFile(v)
	} else if ev.Changed() {
		m.openSingle()
	}
}

// openSingle opens the selected value when exactly one is selected. The lead
// is not used: Ctrl+click makes the toggled value the lead even when it
// removes it from the selection.
func (m *Model) openSingle() {
	if m.Files.Len() != 1 {
		return
	}
	for v := range m.Files.All() {
		m.openFile(v)
	}
}

// openFile opens the page of a sidebar value; sample documents only report.
func (m *Model) openFile(v string) {
	for i := range folders {
		for _, file := range folders[i].files {
			if file.value != v {
				continue
			}
			if file.page != "" {
				m.Page = file.page
			} else {
				m.Status = "Sample documents are not stored · " + file.label
			}
			return
		}
	}
}

// saveDuration is how long the fake save shows its progress bar.
const saveDuration = 2 * time.Second

// startSave begins a fake save; the progress bar requests frames until it ends.
func (m *Model) startSave(now time.Time) {
	m.SaveUntil = now.Add(saveDuration)
	m.Saved = false
	m.Status = "Saving…"
}

// tickSave finishes the fake save once its time has passed.
func (m *Model) tickSave(now time.Time) {
	if !m.SaveUntil.IsZero() && !now.Before(m.SaveUntil) {
		m.SaveUntil = time.Time{}
		m.Saved = true
		m.Status = "Saved · session only"
	}
}

func home(parent gui.Node, m *Model) {
	left, right, _ := parent.SplitPane(gui.Horizontal, &m.EditorWidth, 240, 1600, gui.Key("workspace"), gui.Class("workspace"))
	editor := left.Column(gui.Class("editor-pane"))
	tab := editor.Row(gui.Class("pane-bar"))
	tab.Text("Untitled.txt", gui.Class("document-title"))
	tab.Spacer(gui.Class("stretch"))
	tab.Text("Plain text", gui.Class("hint"))
	if editor.Textarea("Document", &m.Notes, gui.Key("document"), gui.Class("document-editor"), gui.Placeholder("Start writing…")).Changed() {
		m.NewPending = false
		m.Status = "Unsaved changes · session only"
	}
	if m.Saved && editor.Alert(gui.AlertSuccess, "Saved", "The document is kept for this session.", true, gui.Key("saved"), gui.Class("save-alert")).Dismissed() {
		m.Saved = false
	}
	aside := right.Aside(gui.Class("inspector"))
	aside.Text("PROPERTIES", gui.Class("eyebrow"))
	tabs := aside.Tabs(gui.Key("property-tabs"))
	tabs.Tab("General", "general", &m.Tab, gui.Key("general"))
	tabs.Tab("Advanced", "advanced", &m.Tab, gui.Key("advanced"))
	inspector := aside.TabPanel(m.Tab, gui.Class("property-panel"))
	if m.Tab == "advanced" {
		advanced(inspector, m)
	} else {
		general(inspector, m)
	}
	aside.Spacer(gui.Class("stretch"))
	aside.Text("Changes stay in this session.", gui.Class("hint"))
}

func general(inspector gui.Node, m *Model) {
	inspector.Text("Author", gui.Class("field-label"))
	inspector.Input("Author", &m.Name, gui.Key("name"), gui.Placeholder("Your name"))
	if inspector.Button("Apply", gui.Key("continue"), gui.Disabled(m.Name == "")).Activated() {
		m.Status = "Author set to " + m.Name + " · session only"
	}
	inspector.Separator()
	inspector.Text("Interface density", gui.Class("field-label"))
	inspector.Select("Interface density", densities, &m.Density, gui.Key("density"))
}

func advanced(inspector gui.Node, m *Model) {
	inspector.Text("Editor", gui.Class("field-label"))
	inspector.Switch("Word wrap", &m.WordWrap, gui.Key("word-wrap"))
	inspector.Text("Font size", gui.Class("field-label"))
	inspector.Number("Font size", &m.FontSize, 8, 32, 1, gui.Key("font-size"))
	inspector.Separator()
	inspector.Slider(fmt.Sprintf("Volume %.0f %%", m.Volume), &m.Volume, 0, 100, 5, gui.Key("volume"))
}

var densities = []string{"Comfortable", "Compact"}

// densityClass maps a density option to its CSS class without allocating.
func densityClass(density string) string {
	if density == "Compact" {
		return "compact"
	}
	return "comfortable"
}

func fileMenu(header gui.Node, m *Model) {
	menu, open := header.MenuButton("File", gui.Key("file"))
	if !open {
		return
	}
	if menu.Item("New").Activated() {
		m.requestNew()
	}
	if recent, ok := menu.Submenu("Recent"); ok {
		for _, name := range []string{"notes.txt", "todo.md", "draft.txt"} {
			if recent.Item(name).Activated() {
				m.Status = "Recent files are not stored · " + name
			}
		}
	}
	if menu.Item("Preferences").Activated() {
		m.Page = "settings"
		m.Files.Set("settings")
	}
	menu.Separator()
	if menu.Item("About").Activated() {
		m.About = true
	}
}

func about(f *gui.Frame, m *Model) {
	d, ok := f.Dialog(&m.About, gui.Class("about"))
	if !ok {
		return
	}
	d.Heading("NeferGUI demo", gui.Level(2))
	d.Text("An immediate-mode GUI drawn with Vulkan on Wayland.", gui.Class("muted"))
	if d.Button("Close", gui.Key("close-about")).Activated() {
		m.About = false
	}
}

func settings(parent gui.Node, m *Model) {
	bar := parent.Row(gui.Class("pane-bar"))
	bar.Text("Preferences", gui.Class("document-title"))
	pane := parent.Column(gui.Class("preferences-pane"))
	pane.Text("Appearance", gui.Class("field-label"))
	pane.Checkbox("Dark mode", &m.DarkMode, gui.Key("appearance"))
	pane.Text("Rendering", gui.Class("field-label"))
	pane.Text("Wayland · Vulkan · UTF-8", gui.Class("muted"))
	pane.Text("Document properties are available in the editor's right pane.", gui.Class("hint"))
}

// requestNew arms confirmation without changing the document. A second request
// discards it; editing or Cancel disarms the pending request.
func (m *Model) requestNew() {
	if m.Notes != "" && !m.NewPending {
		m.NewPending = true
		m.Status = "Click Discard & new to replace the current document"
		return
	}
	m.Notes = ""
	m.NewPending = false
	m.Page = "home"
	m.Files.Set("home")
	m.Status = "New document · session only"
}

func app(f *gui.Frame, m *Model) {
	theme := "light"
	if m.DarkMode {
		theme = "dark"
	}
	root := f.Root(gui.Class("app"), gui.Class(theme), gui.Class(densityClass(m.Density)))
	header := root.Header(gui.Class("header"))
	header.Heading("NeferGUI", gui.Level(1), gui.Class("logo"))
	fileMenu(header, m)
	newLabel := "New"
	if m.NewPending {
		newLabel = "Discard & new"
	}
	if header.Button(newLabel, gui.Key("new-document"), gui.Tooltip("Start an empty document")).Activated() {
		m.requestNew()
	}
	if m.NewPending && header.Button("Cancel", gui.Key("cancel-new")).Activated() {
		m.NewPending = false
		m.Status = "Ready"
	}
	m.tickSave(time.Now())
	if m.SaveUntil.IsZero() {
		if header.Button("Save", gui.Key("save"), gui.Tooltip("Pretend to save the document")).Activated() {
			m.startSave(time.Now())
		}
	} else if header.Button("Stop saving", gui.Key("stop-save")).Activated() {
		m.SaveUntil = time.Time{}
		m.Status = "Save cancelled"
	}
	header.Text("Untitled.txt", gui.Class("muted"))
	header.Spacer(gui.Class("stretch"))
	label := "Dark mode"
	if m.DarkMode {
		label = "Light mode"
	}
	if header.Button(label, gui.Key("dark-mode"), gui.Class("theme-toggle")).Activated() {
		m.DarkMode = !m.DarkMode
	}
	body := root.Row(gui.Class("body"))
	sidebar := body.Aside(gui.Class("sidebar"))
	sidebar.Text("DOCUMENTS", gui.Class("eyebrow"))
	sidebarTree(sidebar, m)
	sidebar.Spacer(gui.Class("stretch"))
	sidebar.Text("Local workspace", gui.Class("sidebar-note"))
	sidebar.Text("3 documents · in memory", gui.Class("hint"))
	content := body.Main(gui.Class("content"))
	switch m.Page {
	case "home":
		home(content, m)
	case "settings":
		settings(content, m)
	case "data":
		dataPage(content, m)
	}
	footer := root.Footer(gui.Class("status-bar"))
	footer.Text(m.Status)
	// The status bar is on every page, so the save animation (and the frames
	// it requests) runs until the save ends wherever the user goes.
	if !m.SaveUntil.IsZero() {
		footer.ProgressIndeterminate("", gui.Key("saving"), gui.Class("save-progress"))
	}
	footer.Spacer(gui.Class("stretch"))
	footer.Text("UTF-8   •   Plain text", gui.Class("hint"))
	about(f, m)
}
