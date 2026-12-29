package main

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/tidwall/gjson"
)

// ---- tables ----

// cell is one column of a line. It is left out if it has no width
type cell struct {
	text  string
	wide  int
	style lipgloss.Style
}

func (m *model) tableLine(cursor bool, width int, cells ...cell) string {
	base, bar := lipgloss.NewStyle(), " "
	if cursor {
		base, bar = base.Background(m.theme.row), symBar
	}
	line := base.Foreground(m.theme.accent).Render(bar) + base.Render(" ")
	for _, c := range cells {
		if c.wide > 0 {
			line += c.style.Background(base.GetBackground()).Render(pad(c.text, c.wide)) + base.Render(" ")
		}
	}
	return padStyled(line, width, base)
}

func (m *model) tableNames(width int, cells ...cell) string {
	for i := range cells {
		cells[i].style = fg(m.theme.subtle)
	}
	return m.tableLine(false, width, cells...)
}

// ---- sections with an own request ----

// emptyNote says why a section has nothing. It is not shown as an error
type emptyNote string

func (e emptyNote) Error() string { return string(e) }

// sectionSpec describes a section which has an own request, lines and actions
type sectionSpec struct {
	empty string // is shown if there are no items
	// read gets the id and the JSON of the device
	read func(b Backend, device string, doc []byte) ([]Item, error)
	// line draws an item, or the names of the columns if there is no item
	line func(m *model, item *Item, cursor bool, width int) string
	// menu has the actions for the item at the cursor. There can be none, e.g. to add the first one
	menu func(m *model, item *Item) []menuItem
	slow bool // only read again after a change, not regularly
}

func (s section) spec() sectionSpec {
	switch s {
	case measurementsSection:
		return measurementsSpec()
	case configurationSection:
		return sectionSpec{empty: "The device does not list its configurations (c8y_SupportedConfigurations)",
			read: readConfigurations, line: (*model).configLine, menu: (*model).configMenu, slow: true}
	case logsSection:
		return logsSpec()
	case accessSection:
		return accessSpec()
	case childrenSection:
		return childrenSpec()
	case identitySection:
		return identitySpec()
	}
	return sectionSpec{}
}

func (m *model) sectionEntries() (title string, entries []menuItem) {
	spec := m.open.section.spec()
	if spec.menu == nil {
		return "", nil
	}
	if items := m.pageItems(); m.open.cursor < len(items) {
		return items[m.open.cursor].Title, spec.menu(m, &items[m.open.cursor])
	}
	return m.sectionName(m.open.section, nil), spec.menu(m, nil)
}

func (e menuItem) action() action { return action{reads: e.reads, deletes: e.deletes} }

// sectionMenu has the actions which are possible in this mode
func (m *model) sectionMenu() (title string, entries []menuItem) {
	title, entries = m.sectionEntries()
	return title, slices.DeleteFunc(entries, func(e menuItem) bool { return !m.canDo(e.action()) })
}

// sectionKey returns false if the key is not for the section
func (m *model) sectionKey(key string) (tea.Cmd, bool) {
	_, entries := m.sectionEntries()
	for _, entry := range entries {
		switch {
		case entry.key != key:
			continue
		case !m.canDo(entry.action()):
			return m.allowed(entry.action()), true
		case !entry.reads && m.anyBusy(devicesList, []Row{m.open.row}):
			return m.notify(noticeInfo, "This is still being changed"), true
		}
		return entry.do(), true
	}
	// never delete the device if the key was for the line
	return nil, key == "D" && m.open.section.spec().menu != nil
}

// headRows is the number of lines between the names of the sections and the items
func (m *model) headRows() int {
	if m.focus == onPage && m.open.section == softwareSection {
		return 2
	}
	return 1
}

// sectionHead has the filter and the names of the columns
func (m *model) sectionHead(y, width int) []string {
	names := ""
	some := len(m.pageItems()) > 0
	switch m.open.section {
	case softwareSection:
		if some {
			names = m.valueNames(width)
		}
		return []string{m.softwareFilter(1, y, width), names}
	case eventsSection:
		if some {
			names = m.eventLine(Item{Title: "Event", Kind: "Type", Value: "Data"}, false, width, "Time")
		}
	default:
		if line := m.open.section.spec().line; some && line != nil {
			names = line(m, nil, false, width)
		}
	}
	return []string{names}
}

// ---- events ----

// eventLine is one event. A heading has the name of the last column
func (m *model) eventLine(item Item, cursor bool, width int, heading string) string {
	kind, data, when := max(12, min(34, width*27/100)), 0, 13
	if width >= 90 && m.eventsHaveData() {
		data = width * 28 / 100
	}
	if width < 50 {
		kind = 0
	}
	title := item.Title
	if data == 0 && hasFile(Row{Doc: item.Doc}) {
		title = "(file) " + title // there is no column which says it
	}
	cells := []cell{{text: title, wide: max(8, width-kind-data-when-6)}, {text: item.Kind, wide: kind, style: fg(m.theme.info)},
		{text: item.Value, wide: data, style: fg(m.theme.subtle)}, {text: m.ago(item.Time), wide: when, style: fg(m.theme.subtle)}}
	if heading != "" {
		cells[3].text = heading
		return m.tableNames(width, cells...)
	}
	return m.tableLine(cursor, width, cells...)
}

func (m *model) eventsHaveData() bool {
	return slices.ContainsFunc(m.pageItems(), func(item Item) bool { return item.Value != "" })
}

// eventData is what an event has besides its text and type: the file, or the names of the
// fragments and the short values
func eventData(doc gjson.Result) string {
	if a, ok := eventFile(doc); ok {
		if a.size > 0 {
			return a.title() + ", " + fileSize(a.size)
		}
		return a.title()
	}
	var parts []string
	doc.ForEach(func(key, value gjson.Result) bool {
		name := clean(key.String())
		if slices.Contains([]string{"id", "self", "source", "type", "text", "time", "creationTime", "lastUpdated"}, name) {
			return true
		}
		if value.IsObject() || value.IsArray() || len(value.String()) > 40 {
			parts = append(parts, name)
		} else {
			parts = append(parts, name+"="+clean(value.String()))
		}
		return true
	})
	return strings.Join(parts, ", ")
}

// ---- filter of the software ----

// withoutType is the choice for software which does not have a type
const withoutType = "without type"

func kindOf(item Item) string {
	if item.Kind == "" {
		return withoutType
	}
	return item.Kind
}

// kinds are the types of the software. There is nothing to choose if all have the same one
func kinds(items []Item) []string {
	var found []string
	for _, item := range items {
		if kind := kindOf(item); !slices.Contains(found, kind) {
			found = append(found, kind)
		}
	}
	slices.Sort(found)
	return found
}

func (o *openPage) matches(item Item) bool {
	all := strings.ToLower(item.Title + " " + item.Value + " " + item.Kind)
	for word := range strings.FieldsSeq(strings.ToLower(o.search)) {
		if !strings.Contains(all, word) {
			return false
		}
	}
	return true
}

func (o *openPage) filtered() bool { return o.search != "" || o.kind != "" }

func (o *openPage) setFilter(search, kind string) {
	o.search, o.kind, o.cursor = search, kind, 0
}

// pageItems are the lines with a cursor
func (m *model) pageItems() []Item {
	o := m.open
	if o.section == operationsSection && o.key.list == devicesList {
		return m.recentOperations()
	}
	items := m.details[o.key].items(o.section)
	if o.section != softwareSection || !o.filtered() {
		return items
	}
	return slices.DeleteFunc(slices.Clone(items), func(item Item) bool {
		return !o.matches(item) || (o.kind != "" && o.kind != kindOf(item))
	})
}

// softwareKey returns false if the key is not for the filter
func (m *model) softwareKey(key, text string) (tea.Cmd, bool) {
	o := m.open
	if o.typing {
		switch key {
		case "enter":
			o.typing = false
		case "esc":
			o.typing = false
			o.setFilter("", o.kind)
		case "tab", "shift+tab":
			o.typing = false
			return nil, false
		default:
			if by, ok := map[string]int{"up": -1, "down": 1, "pgup": -m.pageRows(), "pgdown": m.pageRows()}[key]; ok {
				m.scrollPage(by)
			} else if value, ok := editText(o.search, key, text); ok {
				o.setFilter(value, o.kind)
			}
		}
		return nil, true
	}
	switch key {
	case "/":
		o.typing = true
	case "f", "F":
		all := kinds(m.details[o.key].items(softwareSection))
		if len(all) < 2 {
			return m.notify(noticeInfo, "All software has the same type"), true
		}
		all = append([]string{""}, all...)
		by := 1
		if key == "F" {
			by = len(all) - 1
		}
		o.setFilter(o.search, all[(max(0, slices.Index(all, o.kind))+by)%len(all)])
	case "esc", "backspace":
		if !o.filtered() {
			return nil, false
		}
		o.setFilter("", "")
	default:
		return nil, false
	}
	return nil, true
}

// softwareFilter is the line with the text of the filter, and one label for each type
func (m *model) softwareFilter(x, y, width int) string {
	t, o := m.theme, m.open
	line := " " + fg(t.subtle).Render("/") + " "
	switch {
	case o.typing:
		line = " " + fg(t.accent).Bold(true).Render("/") + " " + clean(o.search) + fg(t.accent).Render("▏")
		if o.search == "" {
			line += fg(t.subtle).Render("name, version or type")
		}
	case o.search != "":
		line += bold.Render(clean(o.search))
	default:
		line += fg(t.subtle).Render("filter")
	}
	m.zone(x, y, width, 1, func() tea.Cmd { o.typing = true; return nil })
	items := m.details[o.key].items(softwareSection)
	all := kinds(items)
	if len(all) < 2 && !o.filtered() {
		return pad(line, width)
	}
	// the numbers are for the text of the filter
	count := map[string]int{}
	for _, item := range items {
		if o.matches(item) {
			count[kindOf(item)]++
			count[""]++
		}
	}
	labels := append([]string{""}, all...)
	name := func(kind string) string {
		number := count[kind]
		if kind == "" {
			kind = "all"
		}
		return fmt.Sprintf(" %s %d ", kind, number)
	}
	from := max(24, min(ansi.StringWidth(line)+3, width/2))
	line = pad(line, from) + fg(t.accent).Render("f") + " "
	if i := slices.Index(labels, o.kind); i > 1 {
		// the chosen one is always visible, also if there are many
		space := width - from - 4
		for _, kind := range labels[:i+1] {
			space -= ansi.StringWidth(name(kind)) + 1
		}
		if space < 0 {
			labels = slices.Insert(slices.Delete(labels, i, i+1), 1, o.kind)
		}
	}
	for _, kind := range labels {
		label := name(kind)
		if ansi.StringWidth(line)+ansi.StringWidth(label)+2 > width {
			line += fg(t.subtle).Render("…")
			break
		}
		style := fg(t.subtle)
		if kind == o.kind {
			style = lipgloss.NewStyle().Background(t.chip).Foreground(t.accent).Bold(true)
		}
		m.zone(x+ansi.StringWidth(line), y, ansi.StringWidth(label), 1, func() tea.Cmd { o.setFilter(o.search, kind); return nil })
		line += style.Render(label) + " "
	}
	return pad(line, width)
}

// ---- the operations below the page of a device ----

// operationsHeight is the height of the panel with its border, or 0 if it is not shown
func (m *model) operationsHeight() int {
	if m.focus != onPage || m.open.key.list != devicesList || m.hideOperations || m.open.section == operationsSection || m.chartShown() {
		return 0
	}
	switch rows := m.frameHeight(); {
	case rows < 16:
		return 0
	case rows < 30:
		return 5
	}
	return 8
}

// showsOperations is true if new operations are visible without the dialog
func (m *model) showsOperations() bool {
	return m.operationsHeight() > 0 || (m.focus == onPage && m.open.key.list == devicesList && m.open.section == operationsSection)
}

// pageHeight is the height of the page of a row
func (m *model) pageHeight() int { return m.frameHeight() - m.operationsHeight() }

// recentOperations are the ones of the device, with the ones which were just sent. The operations of
// its services belong to the services, so the server does not list them for the device
func (m *model) recentOperations() []Item {
	device := m.open.key.id
	items := slices.Clone(m.details[m.open.key].items(operationsSection))
	for _, j := range m.jobs {
		for _, s := range j.sent {
			if (j.list != devicesList || s.row.ID != device) && (j.list != servicesList || s.row.Source != device) {
				continue
			}
			i := slices.IndexFunc(items, func(item Item) bool { return item.ID == s.item.ID })
			if i < 0 {
				items = append(items, s.item)
			} else if !(sent{item: items[i]}).finished() {
				items[i] = s.item
			}
		}
	}
	slices.SortStableFunc(items, func(a, b Item) int { return b.Time.Compare(a.Time) })
	return items
}

// operationsPanel shows the newest operations, whatever the section is
func (m *model) operationsPanel() []string {
	height := m.operationsHeight()
	if height == 0 {
		return nil
	}
	t, d := m.theme, m.details[m.open.key]
	top, inner := m.headLines()+m.pageHeight(), m.width-2
	f := frame{color: t.border, title: fg(t.subtle).Render("Operations"), right: fg(t.accent).Render("O") + " " + fg(t.subtle).Render("hide")}
	m.zone(0, top, 14, 1, func() tea.Cmd { m.goTo(operationsSection); return nil })
	m.zone(m.width-10, top, 10, 1, m.press("O"))
	items := m.recentOperations()
	var lines []string
	switch {
	case len(items) > 0:
	case d == nil || !d.loaded:
		lines = []string{"  " + m.spinner() + " " + fg(t.subtle).Render("Loading")}
	case d.err != nil:
		lines = []string{"  " + fg(t.subtle).Render("Could not load the operations")}
	default:
		lines = []string{"  " + fg(t.subtle).Render(fmt.Sprintf("No operations in the last %d days", activityDays))}
	}
	for i, item := range items[:min(len(items), height-2)] {
		lines = append(lines, m.operationLine(item, inner))
		m.zone(1, top+1+i, inner, 1, func() tea.Cmd { m.openItem(item); return nil })
	}
	return f.draw(lines, m.width, height)
}

// operationLine is one operation, with the reason of a failure or the start of the output
func (m *model) operationLine(item Item, width int) string {
	icon, style := m.statusIcon(item.Status)
	if item.Status == "PENDING" || item.Status == "EXECUTING" {
		if m.now().Sub(item.Time) < followTime {
			icon = m.spinner()
		}
	}
	state, when := 11, 13
	room := max(8, width-state-when-7)
	title := ansi.Truncate(item.Title, room, "…")
	more, moreStyle := gjson.GetBytes(item.Doc, "failureReason").String(), fg(m.theme.bad)
	if more == "" {
		more, moreStyle = firstLine(gjson.GetBytes(item.Doc, "c8y_Command.result").String()), fg(m.theme.subtle)
	}
	if rest := room - ansi.StringWidth(title) - 2; more != "" && rest > 6 {
		title += "  " + moreStyle.Render(ansi.Truncate(clean(more), rest, "…"))
	}
	return "  " + style.Render(icon) + " " + pad(title, room) + " " + style.Render(pad(strings.ToLower(item.Status), state)) + " " +
		fg(m.theme.subtle).Render(pad(m.ago(item.Time), when))
}

func firstLine(s string) string {
	for line := range strings.Lines(s) {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}
