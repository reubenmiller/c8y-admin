package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/tidwall/gjson"
)

const (
	getConfig  = "c8y_UploadConfigFile" // the device uploads it
	sendConfig = "c8y_DownloadConfigFile"
	// installedConfig is the start of the fragment with the configuration which the device installed
	installedConfig = "c8y_Configuration_"
	// fileLimit is the size of a file which is still shown
	fileLimit = 5 << 20
)

// configTypes are the configurations which a device has
func configTypes(doc []byte) []string {
	var found []string
	add := func(name string) {
		if name != "" && !slices.Contains(found, name) {
			found = append(found, name)
		}
	}
	for _, name := range gjson.GetBytes(doc, "c8y_SupportedConfigurations").Array() {
		add(name.String())
	}
	for name := range installed(doc) {
		add(name)
	}
	slices.SortFunc(found, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	return found
}

// installed returns what the device says about each configuration
func installed(doc []byte) map[string]json.RawMessage {
	found := map[string]json.RawMessage{}
	all, _ := fields(doc)
	for _, f := range all {
		if name, ok := strings.CutPrefix(f.name, installedConfig); ok {
			found[cmp.Or(gjson.GetBytes(f.value, "type").String(), name)] = f.value
		}
	}
	return found
}

// configItems has one line for each configuration. The JSON has both sources: what is installed, and
// the event with the file which the device sent the last time
func configItems(doc []byte, events map[string][]byte) []Item {
	known := installed(doc)
	var items []Item
	for _, name := range configTypes(doc) {
		all := []field{{"type", marshal(name)}}
		if value, ok := known[name]; ok {
			all = append(all, field{"installed", value})
		}
		item := Item{ID: name, Title: clean(name)}
		if event := events[name]; event != nil {
			all = append(all, field{"file", event})
			item.Time = when(gjson.ParseBytes(event), "time")
		}
		item.Doc = object(all)
		items = append(items, item)
	}
	return items
}

// configLine is one configuration, or the names of the columns
func (m *model) configLine(item *Item, cursor bool, width int) string {
	name := max(12, min(50, width*36/100))
	last, heading := 34, "Read from the device"
	if width < 90 {
		last, heading = 14, "Last read"
	}
	set := max(0, width-name-last-5)
	if item == nil {
		return m.tableNames(width, cell{text: "Configuration", wide: name}, cell{text: "Installed", wide: set}, cell{text: heading, wide: last})
	}
	doc := gjson.ParseBytes(item.Doc)
	now := ""
	if value := doc.Get("installed"); value.Exists() {
		now = strings.Trim(m.ago(when(value, "time"))+", "+text(value, "name"), ", ")
	}
	read, style := "not yet", fg(m.theme.subtle)
	if file := doc.Get("file"); file.Exists() {
		read, style = m.ago(item.Time), style.UnsetForeground()
		if last > 20 {
			read += ", " + eventData(file)
		}
	}
	return m.tableLine(cursor, width, cell{text: item.Title, wide: name}, cell{text: now, wide: set, style: fg(m.theme.subtle)}, cell{text: read, wide: last, style: style})
}

func readConfigurations(b Backend, device string, doc []byte) ([]Item, error) {
	events, err := b.Configurations(device, configTypes(doc))
	return configItems(doc, events), err
}

// configMenu is what can be done with one configuration
func (m *model) configMenu(selected *Item) []menuItem {
	if selected == nil {
		return nil
	}
	item := *selected
	device := m.open.row
	if d := m.details[m.open.key]; d != nil && d.doc != nil {
		device = makeRow(devicesList, d.doc)
	}
	target := opTarget{rows: []Row{device}}
	kind := item.ID
	return []menuItem{{key: "enter", label: "Show", short: "show", reads: true, do: func() tea.Cmd { return m.readFile(device, item, false) }},
		{key: "g", label: "Get it from the device", short: "get", note: target.note(getConfig), do: func() tea.Cmd {
			m.opTarget = target
			return m.getConfiguration(kind)
		}},
		{key: "e", label: "Edit and send", short: "edit", note: target.note(sendConfig), do: func() tea.Cmd { return m.readFile(device, item, true) }},
		{key: "p", label: "Send one of the repository", short: "send another", note: target.note(sendConfig), do: func() tea.Cmd {
			m.opTarget = target
			return m.sendConfiguration(kind)
		}},
		{key: "i", label: "Send a file of this computer", note: target.note(sendConfig), do: func() tea.Cmd {
			m.ask(form{title: "Send " + item.Title + " to " + device.Title, fields: []formField{
				{name: "file", label: "File", needed: true, hint: "path on this computer", check: isFile}}, done: func(f *form) tea.Cmd {
				return m.storeAndSend(device, kind, homePath(f.value("file")), nil)
			}})
			return nil
		}}}
}

// getConfiguration asks the devices to upload the file. This changes nothing on them, so it is only
// confirmed if there is something to know before
func (m *model) getConfiguration(kind string) tea.Cmd {
	label := "Get " + clean(kind)
	body := []field{{"description", marshal("Get the configuration " + kind)}, {getConfig, marshal(map[string]string{"type": kind})}}
	if len(m.opTarget.rows) > 1 || m.opTarget.group || len(m.operationWarnings(m.opTarget.rows, getConfig)) > 0 {
		return m.sendTo(label, body)
	}
	return m.sendNow(label, body)
}

// sendConfiguration lets the user choose a file of the repository. kind limits them to one type
func (m *model) sendConfiguration(kind string) tea.Cmd {
	title := "Choose the configuration"
	filter := map[string]string{}
	if kind != "" {
		title += " of the type " + clean(kind)
		filter["type"] = kind
	}
	return m.pickFiltered(title, configurationList, nil, filter, false, "", func(rows []Row) tea.Cmd {
		doc := gjson.ParseBytes(rows[0].Doc)
		label := "Send the configuration " + rows[0].Title
		return m.sendTo(label, configBody(label, cmp.Or(kind, doc.Get("configurationType").String()), doc.Get("name").String(), doc.Get("url").String()))
	})
}

func configBody(label, kind, name, address string) []field {
	return []field{{"description", marshal(label)}, {sendConfig, marshal(map[string]string{"url": address, "type": kind, "name": name})}}
}

// ---- files ----

// file is a text file which is shown, e.g. a configuration which the device sent
type file struct {
	device Row
	item   Item
	text   []byte
	// of says where it is from, if it is not from the device
	of     string
	name   string // the name to save it with
	mime   string
	config bool // a configuration, which can be edited
}

type fileMsg struct {
	file file
	edit bool
	err  error
}

func (m *model) readFile(device Row, item Item, edit bool) tea.Cmd {
	event := gjson.GetBytes(item.Doc, "file.id").String()
	if event == "" {
		text := "The device did not send " + item.Title + " yet"
		if m.session.canUpdate() {
			text += ". Press g to get it"
		}
		return m.notify(noticeInfo, text)
	}
	m.preparing = "Reading " + item.Title
	backend := m.backend
	return func() tea.Msg {
		text, err := backend.File(event)
		return fileMsg{file{device: device, item: item, text: text, name: fileName(item.ID), config: true}, edit, err}
	}
}

// outdatedFile is true if the device installed another file after this one was read
func outdatedFile(item Item) bool {
	return when(gjson.GetBytes(item.Doc, "installed"), "time").After(item.Time)
}

func isText(data []byte) bool { return utf8.Valid(data) && !slices.Contains(data, 0) }

func (m *model) fileRead(msg fileMsg) tea.Cmd {
	m.preparing = ""
	f := msg.file
	switch {
	case m.quitting:
		return nil
	case msg.err != nil:
		return m.notify(noticeError, "Could not read "+f.item.Title+": "+msg.err.Error())
	case !isText(f.text) && !f.config:
		return m.notText(f)
	case !isText(f.text):
		return m.notify(noticeError, fmt.Sprintf("%s is not a text (%s)", f.item.Title, fileSize(int64(len(f.text)))))
	case msg.edit:
		return m.openEditor(draft{list: devicesList, row: f.device, config: f.item.ID, outdated: outdatedFile(f.item), before: f.text, text: f.text})
	}
	m.file, m.popup, m.scroll = f, filePopup, 0
	return nil
}

func (m *model) fileLines(width int) []string {
	if len(strings.TrimSpace(string(m.file.text))) == 0 {
		return []string{"  " + fg(m.theme.subtle).Render("The file is empty")}
	}
	lines := textLines(string(m.file.text), width-4)
	for i := range lines {
		lines[i] = "  " + lines[i]
	}
	return lines
}

func (m *model) fileKey(key string) tea.Cmd {
	switch key {
	case "esc", "q", "enter", "backspace":
		m.popup = noPopup
	case "y":
		return m.copied(string(m.file.text), m.file.item.Title)
	case "w":
		m.popup = noPopup
		data := m.file.text
		return m.saveAs("Save "+m.file.item.Title, m.file.name, func(path string) tea.Cmd { return m.writeFile(path, data) })
	case "e":
		if !m.file.config {
			return nil
		}
		if !m.session.canUpdate() {
			return m.readOnly()
		}
		m.popup = noPopup
		return m.fileRead(fileMsg{file: m.file, edit: true})
	case "home":
		m.scroll = 0
	case "end":
		m.scroll = m.scrollable
	default:
		m.scrollKey(key)
	}
	return nil
}

// editedConfiguration sends the text of the editor to the device
func (m *model) editedConfiguration(d draft) tea.Cmd {
	if string(d.text) == string(d.before) {
		return m.notify(noticeInfo, "Nothing was changed, and nothing was sent")
	}
	path, err := m.tempFile(d.config, d.text)
	if err != nil {
		return m.notify(noticeError, "Could not write the file: "+err.Error())
	}
	var warnings []string
	if d.outdated {
		warnings = append(warnings, "Another file was installed after this one was read from the device. Get it again to see it.")
	}
	return m.storeAndSend(d.row, d.config, path, diff(strings.TrimSuffix(string(d.before), "\n"), strings.TrimSuffix(string(d.text), "\n")), warnings...)
}

// tempFile keeps a file until it is stored or the program ends, so a failed upload can be tried again
func (m *model) tempFile(name string, text []byte) (string, error) {
	if m.tempDir == "" {
		dir, err := os.MkdirTemp("", "c8y-admin-")
		if err != nil {
			return "", err
		}
		m.tempDir = dir
	}
	dir, err := os.MkdirTemp(m.tempDir, "")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, fileName(name))
	return path, os.WriteFile(path, text, 0o600)
}

// fileName makes a name for a file of a type, which can be a path
func fileName(kind string) string {
	name := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, r) || r < ' ' {
			return '_'
		}
		return r
	}, kind)
	if name = strings.Trim(name, "_. "); name == "" {
		return "configuration"
	}
	return name
}

// storeAndSend uploads a file to the repository, where the device gets it, and then sends the
// operation
func (m *model) storeAndSend(device Row, kind, path string, preview []string, warnings ...string) tea.Cmd {
	name := fmt.Sprintf("%s (%s, %s)", clean(kind), device.Title, m.now().Local().Format("2006-01-02 15:04:05"))
	c := create("configuration", name, []string{"configuration", "create", "--name", placeholder, "--configurationType", kind, "--file", path, "--output", "json", "--compact"})
	c.Say, c.Past = "Send the changed "+clean(kind)+" to "+device.Title, "Stored %s"
	if preview == nil {
		c.Say = "Send " + filepath.Base(path) + " as " + clean(kind) + " to " + device.Title
	}
	c.Preview = preview
	c.Note = "The file is stored in the repository as " + name + ". The device gets it from there."
	c.Warn = strings.Join(slices.Concat(warnings, m.operationWarnings([]Row{device}, sendConfig)), " ")
	m.complete(configurationList, &c)
	m.confirm(&job{list: configurationList, commands: []Command{c}, then: func(j *job) tea.Cmd {
		if m.tempDir != "" && strings.HasPrefix(path, m.tempDir+string(filepath.Separator)) {
			_ = os.Remove(path) // it can have secrets
		}
		address := ""
		for line := range strings.Lines(strings.Join(j.outputs, "\n")) {
			address = cmp.Or(gjson.Get(line, "url").String(), address)
		}
		if address == "" {
			return m.notify(noticeError, "Nothing was sent to the device: the file was stored, but its address is not known")
		}
		m.opTarget = opTarget{rows: []Row{device}}
		label := "Send the configuration " + clean(kind)
		return m.sendNow(label, configBody(label, kind, name, address))
	}})
	return nil
}
