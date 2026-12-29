package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// serverFields of managed objects are set by the server, and are left out of the text to edit
var serverFields = []string{"id", "self", "creationTime", "lastUpdated", "childDevices", "childAssets", "childAdditions",
	"deviceParents", "assetParents", "additionParents", "c8y_ActiveAlarmsStatus", "c8y_Availability", "c8y_Connection",
	"c8y_LatestMeasurements", "c8y_SupportedSeries", "c8y_SupportedMeasurements"}

// ownFields are the fields of users and tenants which can be changed
var ownFields = map[list][]string{
	usersList: {"enabled", "displayName", "email", "firstName", "lastName", "phone", "newsletter", "shouldResetPassword", "customProperties"},
	tenantsList: {"company", "domain", "contactName", "contactPhone", "adminName", "adminEmail", "allowCreateTenants",
		"customProperties"},
}

func canEditField(l list, name string) bool {
	if l == deviceUsersList {
		l = usersList
	}
	if own := ownFields[l]; own != nil {
		return slices.Contains(own, name)
	}
	return !slices.Contains(serverFields, name)
}

// field is one name and value at the top level of a JSON object
type field struct {
	name  string
	value json.RawMessage
}

// fields returns the top level of a JSON object in its order. Values are kept as they were
// written, so also large numbers stay exact
func fields(doc []byte) ([]field, error) {
	dec := json.NewDecoder(bytes.NewReader(doc))
	if token, err := dec.Token(); err != nil {
		return nil, err
	} else if token != json.Delim('{') {
		return nil, errors.New("the text must be a JSON object: { ... }")
	}
	var found []field
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return nil, err
		}
		name, _ := token.(string)
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		if slices.ContainsFunc(found, func(f field) bool { return f.name == name }) {
			return nil, fmt.Errorf("%q is there twice", name)
		}
		found = append(found, field{name, value})
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, errors.New("there is text after the JSON object")
	}
	return found, nil
}

func find(list []field, name string) (json.RawMessage, bool) {
	for _, f := range list {
		if f.name == name {
			return f.value, true
		}
	}
	return nil, false
}

// object writes the fields as one JSON object
func object(list []field) []byte {
	var out bytes.Buffer
	out.WriteByte('{')
	for i, f := range list {
		if i > 0 {
			out.WriteByte(',')
		}
		out.Write(marshal(f.name))
		out.WriteByte(':')
		_ = json.Compact(&out, f.value)
	}
	out.WriteByte('}')
	return out.Bytes()
}

// marshal is json.Marshal without \u003c for <
func marshal(value any) []byte {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(value)
	return bytes.TrimSpace(out.Bytes())
}

func pretty(doc []byte) []byte {
	var out bytes.Buffer
	if err := json.Indent(&out, doc, "", "  "); err != nil {
		return doc
	}
	return out.Bytes()
}

// editable is the text for the editor: only what can be changed
func editable(l list, doc []byte) ([]byte, error) {
	all, err := fields(doc)
	if err != nil {
		return nil, err
	}
	all = slices.DeleteFunc(all, func(f field) bool { return !canEditField(l, f.name) })
	return append(pretty(object(all)), '\n'), nil
}

// sameJSON compares values, not how they are written: 1.10 is 1.1, and the order of names in an
// object does not matter
func sameJSON(a, b json.RawMessage) bool {
	decode := func(raw json.RawMessage) any {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var value any
		if dec.Decode(&value) != nil {
			return errors.New("invalid")
		}
		return normalize(value)
	}
	return reflect.DeepEqual(decode(a), decode(b))
}

func normalize(value any) any {
	switch value := value.(type) {
	case json.Number:
		// a huge exponent would need a lot of memory
		if i := strings.IndexAny(value.String(), "eE"); i >= 0 && len(value.String())-i > 5 {
			return value.String()
		}
		if number, ok := new(big.Rat).SetString(value.String()); ok {
			return "number " + number.RatString()
		}
	case []any:
		for i := range value {
			value[i] = normalize(value[i])
		}
	case map[string]any:
		for name := range value {
			value[name] = normalize(value[name])
		}
	}
	return value
}

// changedFields compares two objects. A field which was removed is sent as null
func changedFields(l list, before, after []byte) ([]field, error) {
	old, err := fields(before)
	if err != nil {
		return nil, err
	}
	now, err := fields(after)
	if err != nil {
		return nil, err
	}
	var changed []field
	for _, f := range now {
		if value, ok := find(old, f.name); ok && sameJSON(value, f.value) {
			continue
		}
		if !canEditField(l, f.name) {
			return nil, fmt.Errorf("%q can't be changed here", f.name)
		}
		changed = append(changed, f)
	}
	for _, f := range old {
		if _, ok := find(now, f.name); !ok {
			changed = append(changed, field{f.name, json.RawMessage("null")})
		}
	}
	return changed, nil
}

// notApplied returns the names of the fields which don't have the wanted value
func notApplied(body []field, doc []byte) []string {
	now, err := fields(doc)
	if err != nil {
		return []string{err.Error()}
	}
	var names []string
	for _, f := range body {
		value, ok := find(now, f.name)
		if string(f.value) == "null" && !ok {
			continue
		}
		if !ok || !sameJSON(value, f.value) {
			names = append(names, f.name)
		}
	}
	return names
}

// diff compares texts line by line. Each line starts with "+", "-" or a space. Equal lines
// which are not next to a change are left out
func diff(before, after string) []string {
	a, b := strings.Split(before, "\n"), strings.Split(after, "\n")
	if before == "" {
		a = nil
	}
	if after == "" {
		b = nil
	}
	var lines []string
	if len(a)*len(b) > 4_000_000 {
		for _, line := range a {
			lines = append(lines, "-"+line)
		}
		for _, line := range b {
			lines = append(lines, "+"+line)
		}
		return lines
	}
	// common[i][j] is the number of common lines of a[i:] and b[j:]
	common := make([][]int32, len(a)+1)
	for i := range common {
		common[i] = make([]int32, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				common[i][j] = common[i+1][j+1] + 1
			} else {
				common[i][j] = max(common[i+1][j], common[i][j+1])
			}
		}
	}
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			lines = append(lines, " "+a[i])
			i, j = i+1, j+1
		case j == len(b) || (i < len(a) && common[i+1][j] >= common[i][j+1]):
			lines = append(lines, "-"+a[i])
			i++
		default:
			lines = append(lines, "+"+b[j])
			j++
		}
	}
	// keep the changes and two lines around them
	var out []string
	last := -1
	for i, line := range lines {
		near := slices.ContainsFunc(lines[max(0, i-2):min(len(lines), i+3)], func(s string) bool { return s[0] != ' ' })
		if !near {
			continue
		}
		if i > last+1 && last >= 0 {
			out = append(out, " ...")
		}
		out, last = append(out, line), i
	}
	return out
}

// diffFields shows the changes of an object
func diffFields(current []field, body []field) []string {
	text := func(name string, value json.RawMessage, ok bool) string {
		if !ok || string(value) == "null" {
			return ""
		}
		return string(marshal(name)) + ": " + string(pretty(value))
	}
	var lines []string
	for _, f := range body {
		value, ok := find(current, f.name)
		lines = append(lines, diff(text(f.name, value, ok), text(f.name, f.value, true))...)
	}
	return lines
}

// ---- editing ----

// draft is a JSON text which the user edits
type draft struct {
	list   list
	row    Row
	before []byte // the text when the editor was opened
	text   []byte
	err    error
	// part is the JSON with the hidden properties, if the text only has the shown ones
	part *node
	// operation is true if the text is a new operation for the targets, not a change of the row
	operation bool
	target    opTarget
	// config is the type of a configuration. The text is its file, and the row is the device
	config   string
	outdated bool // the device has a newer file
	// rows are several rows which get the same change. The text has what is the same in all of them
	rows []Row
}

// edit is a change of the JSON of one row
type edit struct {
	list   list
	row    Row
	base   []field // the values which the user saw
	body   []field
	undoes *job
}

type (
	draftMsg struct {
		draft draft
		err   error
	}
	editedMsg struct {
		draft draft
		text  []byte
		err   error
	}
	// currentMsg has the JSON of the server, just before the user confirms
	currentMsg struct {
		edit edit
		doc  []byte
		err  error
	}
)

var errNothingShown = errors.New("The filter shows nothing which can be changed. E edits the whole JSON")

// startEdit reads the JSON and opens the editor. With a filter, only what it shows can be edited
func (m *model) startEdit(l list, rows []Row, filter string) tea.Cmd {
	switch {
	case !m.session.canUpdate():
		return m.readOnly()
	case len(rows) == 0:
		return nil
	case m.anyBusy(l, rows):
		return m.notify(noticeInfo, "This is still being changed")
	case len(rows) > 1 && !l.remote():
		return m.notify(noticeInfo, "The JSON can be edited for one at a time")
	case len(rows) > 1:
		text, err := editable(l, sharedJSON(rows))
		if err != nil {
			return m.notify(noticeError, "Could not read the JSON: "+err.Error())
		}
		return m.openEditor(draft{list: l, rows: rows, before: text, text: text})
	}
	row, backend := rows[0], m.backend
	m.preparing = "Opening the JSON of " + row.Title
	return func() tea.Msg {
		doc, err := backend.Doc(l, row.ID)
		if err != nil {
			return draftMsg{err: err}
		}
		text, err := editable(l, doc)
		d := draft{list: l, row: row, before: text, text: text}
		if conditions := parseFilter(filter); err == nil && len(conditions) > 0 {
			d.part = newTree(text)
			d.part.filter(conditions, !narrows(conditions))
			if len(d.part.shownKids()) == 0 {
				return draftMsg{err: errNothingShown}
			}
			d.text = append(pretty(d.part.shownJSON()), '\n')
		}
		return draftMsg{d, err}
	}
}

// edited checks the text when the editor is closed
func (m *model) edited(msg editedMsg) tea.Cmd {
	d := msg.draft
	m.draft = nil
	if msg.err != nil {
		return m.notify(noticeError, "Could not edit: "+msg.err.Error())
	}
	d.text = msg.text
	if d.config != "" {
		return m.editedConfiguration(d)
	}
	if d.operation {
		return m.editedOperation(d)
	}
	after, err := d.text, error(nil)
	if d.part != nil {
		if _, err = fields(d.text); err == nil {
			after, err = d.part.merge(d.text)
		}
	}
	var body []field
	if err == nil {
		body, err = changedFields(d.list, d.before, after)
	}
	if err != nil {
		return m.keepDraft(d, err)
	}
	if len(body) == 0 {
		return m.notify(noticeInfo, "Nothing was changed")
	}
	if len(d.rows) > 0 {
		return m.editAll(d, body)
	}
	base, _ := fields(d.before)
	return m.propose(edit{list: d.list, row: d.row, base: base, body: body})
}

// sharedJSON has the properties which are the same in all rows
func sharedJSON(rows []Row) []byte {
	shared, _ := fields(rows[0].Doc)
	for _, row := range rows[1:] {
		all, _ := fields(row.Doc)
		shared = slices.DeleteFunc(shared, func(f field) bool {
			value, ok := find(all, f.name)
			return !ok || (string(value) != string(f.value) && !sameJSON(value, f.value))
		})
	}
	return object(shared)
}

// editAll sends the same change to several rows. Undo restores the values of each row
func (m *model) editAll(d draft, body []field) tea.Cmd {
	change := func(body []field, rows []Row) Command {
		return Command{Do: []string{"inventory", "update", "--id", placeholder, "--data", string(object(body))}, Rows: rows, Sign: symAdd,
			Say: "Change the JSON of %s", Past: "Changed the JSON of %s",
			Want: func(doc []byte, exists bool) bool { return exists && len(notApplied(body, doc)) == 0 }}
	}
	c := change(body, d.rows)
	at := map[string]int{}
	for _, row := range d.rows {
		all, _ := fields(row.Doc)
		var old []field
		for _, f := range body {
			value, ok := find(all, f.name)
			if !ok {
				value = json.RawMessage("null")
			}
			old = append(old, field{f.name, value})
		}
		key := string(object(old))
		if _, ok := at[key]; !ok {
			at[key] = len(c.Back)
			c.Back = append(c.Back, change(old, nil))
		}
		c.Back[at[key]].Rows = append(c.Back[at[key]].Rows, row)
	}
	current, _ := fields(d.before)
	c.Preview = diffFields(current, body)
	c.Warn = "Each property which is shown here is replaced in all of them, also where it has another value now."
	return m.run(d.list, c)
}

// keepDraft offers to open the editor again, so the work is not lost
func (m *model) keepDraft(d draft, err error) tea.Cmd {
	d.err = err
	m.draft = &d
	m.popup, m.scroll = draftPopup, 0
	return nil
}

func (m *model) draftKey(key string) tea.Cmd {
	switch key {
	case "e", "enter":
		m.popup = noPopup
		return m.openEditor(*m.draft)
	case "esc", "q":
		m.popup, m.draft = noPopup, nil
		return m.notify(noticeInfo, "The text was discarded")
	}
	return nil
}

// propose reads the JSON again and shows the differences. Only the changed fields are sent, and
// the dialog warns if somebody else changed one of them meanwhile
func (m *model) propose(e edit) tea.Cmd {
	m.preparing = "Comparing with the server"
	backend := m.backend
	return func() tea.Msg {
		doc, err := backend.Doc(e.list, e.row.ID)
		return currentMsg{e, doc, err}
	}
}

func (m *model) confirmEdit(msg currentMsg) tea.Cmd {
	e := msg.edit
	current, err := fields(msg.doc)
	if msg.err != nil {
		err = msg.err
	}
	if err != nil {
		return m.notify(noticeError, fmt.Sprintf("Could not read %s: %s", e.row.Title, err))
	}
	var undo []field
	var conflicts []string
	for _, f := range e.body {
		value, ok := find(current, f.name)
		if !ok {
			value = json.RawMessage("null")
		}
		undo = append(undo, field{f.name, value})
		base, had := find(e.base, f.name)
		if !had {
			base = json.RawMessage("null")
		}
		if !sameJSON(base, value) {
			conflicts = append(conflicts, f.name)
		}
	}
	preview := diffFields(current, e.body)
	if len(preview) == 0 {
		return m.notify(noticeInfo, "Nothing to change")
	}
	m.confirm(&job{list: e.list, undoes: e.undoes, conflicts: conflicts, commands: []Command{{
		Kind: editDoc, List: e.list, Rows: []Row{e.row}, Body: e.body, Undo: undo, Preview: preview,
	}}})
	return nil
}

// runEditor opens the text in the editor of the user
func runEditor(d draft) tea.Cmd {
	failed := func(err error) tea.Cmd { return func() tea.Msg { return editedMsg{draft: d, err: err} } }
	folder, err := os.MkdirTemp("", "c8y-admin-")
	if err != nil {
		return failed(err)
	}
	name := "edit.json"
	if d.config != "" {
		name = fileName(d.config) // editors choose the colors by its extension
	}
	path := filepath.Join(folder, name)
	if err := os.WriteFile(path, d.text, 0o600); err != nil {
		_ = os.RemoveAll(folder)
		return failed(err)
	}
	return tea.Exec(&terminalCommand{Cmd: editorCommand(path)}, func(err error) tea.Msg {
		defer func() { _ = os.RemoveAll(folder) }()
		if err != nil {
			return editedMsg{draft: d, err: fmt.Errorf("the editor failed (%w). Set EDITOR to use another one", err)}
		}
		text, err := os.ReadFile(path)
		return editedMsg{d, text, err}
	})
}

// editorCommand uses VISUAL or EDITOR, which can have arguments, e.g. "code --wait"
func editorCommand(path string) *exec.Cmd {
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if runtime.GOOS == "windows" {
		if editor == "" {
			editor = "notepad"
		}
		words := strings.Fields(editor)
		return exec.Command(words[0], append(words[1:], path)...)
	}
	if editor == "" {
		editor = "vi"
	}
	return exec.Command("sh", "-c", editor+` "$1"`, "sh", path)
}
