package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/tidwall/gjson"
)

// pageRows is the number of lines on the page of a row, without the border and the sections
func (m *model) pageRows() int { return max(1, m.frameHeight()-4) }

func (m *model) sectionName(s section, d *detail) string {
	count := func(name string, items []Item) string {
		if d == nil || !d.loaded {
			return name
		}
		if len(items) == activitySize {
			return fmt.Sprintf("%s %d+", name, len(items))
		}
		return fmt.Sprintf("%s %d", name, len(items))
	}
	switch s {
	case alarmsSection:
		return count("Alarms", d.items(s))
	case operationsSection:
		return count("Operations", d.items(s))
	case jsonSection:
		return "JSON"
	}
	return "Overview"
}

func (d *detail) items(s section) []Item {
	switch {
	case d == nil:
	case s == alarmsSection:
		return d.activity.Alarms
	case s == operationsSection:
		return d.activity.Operations
	}
	return nil
}

// pageFrame draws the page of one row
func (m *model) pageFrame() []string {
	t, o := m.theme, m.open
	d := m.details[o.key]
	inner, top := m.width-2, m.headLines()+1
	f := frame{color: t.accent, title: bold.Render(o.row.Title)}
	if m.popup != noPopup {
		f.color = t.border
	}
	f.right = fg(t.subtle).Render(o.key.list.noun() + " " + clean(o.key.id))
	if d == nil || d.loading {
		f.right = m.spinner() + " " + f.right
	}
	line := " "
	for _, s := range o.sections() {
		label := " " + m.sectionName(s, d) + " "
		m.zone(ansi.StringWidth(line)+1, top, ansi.StringWidth(label), 1, func() tea.Cmd { m.goTo(s); return nil })
		if s == o.section {
			line += lipgloss.NewStyle().Background(t.chip).Foreground(t.accent).Bold(true).Render(label)
		} else {
			line += fg(t.subtle).Render(label)
		}
		line += " "
	}
	body, rows := m.pageBody(), m.pageRows()
	from := max(0, min(o.scroll, len(body)-rows))
	if items := m.pageItems(); len(items) > 0 {
		from = max(0, min(o.cursor-rows/2, len(body)-rows))
		for i := from; i < min(len(items), from+rows); i++ {
			m.zone(1, top+2+i-from, inner, 1, func() tea.Cmd { o.cursor = i; return m.pageKey("enter") })
		}
	}
	f.offset, f.total = from, len(body)+2
	return f.draw(append([]string{line, ""}, body[from:min(len(body), from+rows)]...), m.width, m.frameHeight())
}

// pageBody has all lines of the open section
func (m *model) pageBody() []string {
	t, o, width := m.theme, m.open, m.width-4
	d := m.details[o.key]
	note := func(text string) []string { return []string{"  " + fg(t.subtle).Render(text)} }
	var lines []string
	if d != nil && d.err != nil {
		for _, text := range wrap("Could not load everything: "+clean(d.err.Error())+". Press r to try again.", max(6, width-2)) {
			lines = append(lines, "  "+fg(t.bad).Render(text))
		}
	}
	if d == nil || !d.loaded {
		return []string{"  " + m.spinner() + " " + fg(t.subtle).Render("Loading")}
	}
	switch o.section {
	case jsonSection:
		return append(lines, d.wrapped(width, t)...)
	case overviewSection:
		return append(lines, m.overview(o.row, d, width, 5)...)
	}
	items := d.items(o.section)
	if len(items) == 0 && len(lines) == 0 {
		if o.section == alarmsSection {
			return note("No active alarms")
		}
		return note(fmt.Sprintf("No operations in the last %d days", activityDays))
	}
	// the cursor is on an item, so an error stays above the items only when there are none
	if len(items) == 0 {
		return lines
	}
	lines = nil
	for i, item := range items {
		lines = append(lines, m.itemLine(item, i == o.cursor, m.width-2))
	}
	return lines
}

// wrapped returns the JSON with long lines broken. It is kept, as it can have thousands of lines
func (d *detail) wrapped(width int, t theme) []string {
	if d.width != width || d.dark != t.dark || d.drawn == nil {
		d.width, d.dark, d.drawn = width, t.dark, jsonLines(d.lines, width, t)
	}
	return d.drawn
}

// jsonLines colors the names, and breaks long lines
func jsonLines(lines []string, width int, t theme) []string {
	out := []string{}
	for _, line := range lines {
		indent := len(line) - len(strings.TrimLeft(line, " "))
		name := 0
		if strings.HasPrefix(line[indent:], `"`) {
			if i := strings.Index(line, `": `); i > 0 {
				name = i + 1
			}
		}
		for i, part := range cut(line, max(10, width)) {
			if i == 0 && name > 0 && name <= len(part) {
				part = fg(t.info).Render(part[:name]) + part[name:]
			}
			out = append(out, "  "+part)
		}
	}
	return out
}

// cut breaks a line at the width, also inside words
func cut(line string, width int) []string {
	if len(line) <= width {
		return []string{line}
	}
	return strings.Split(ansi.Hardwrap(line, width, true), "\n")
}

// textLines makes a text of a device safe for the screen
func textLines(text string, width int) []string {
	var lines []string
	for line := range strings.SplitSeq(strings.TrimRight(text, "\r\n\t "), "\n") {
		line = strings.TrimRight(line, "\r")
		// a progress bar writes the same line again and again
		line = line[strings.LastIndex(line, "\r")+1:]
		lines = append(lines, cut(clean(strings.ReplaceAll(line, "\t", "    ")), max(6, width))...)
	}
	return lines
}

func (m *model) ago(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := m.now().Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}

func (m *model) severityStyle(severity string) lipgloss.Style {
	switch strings.ToLower(severity) {
	case "critical":
		return fg(m.theme.bad).Bold(true)
	case "major":
		return fg(m.theme.accent)
	case "minor":
		return fg(m.theme.info)
	}
	return fg(m.theme.subtle)
}

func (m *model) statusIcon(status string) (string, lipgloss.Style) {
	switch status {
	case "SUCCESSFUL":
		return symYes, fg(m.theme.good)
	case "FAILED":
		return symNo, fg(m.theme.bad)
	case "EXECUTING":
		return symSome, fg(m.theme.accent)
	}
	return "·", fg(m.theme.subtle)
}

// itemLine is one alarm or operation
func (m *model) itemLine(item Item, cursor bool, width int) string {
	base, bar := lipgloss.NewStyle(), " "
	if cursor {
		base, bar = base.Background(m.theme.row), symBar
	}
	icon, style := m.statusIcon(item.Status)
	state := strings.ToLower(item.Status)
	if item.Severity != "" {
		icon, style, state = symWarn, m.severityStyle(item.Severity), strings.ToLower(item.Severity)
		if item.Status == "ACKNOWLEDGED" {
			state += ", seen"
		}
	}
	style = style.Background(base.GetBackground())
	stateWide, whenWide := 14, 13
	if width < 60 {
		stateWide = 0
	}
	if width < 34 {
		whenWide = 0
	}
	line := base.Foreground(m.theme.accent).Render(bar) + style.Render(icon) + base.Render(" "+pad(item.Title, max(1, width-5-stateWide-whenWide))+" ") +
		style.Render(pad(state, stateWide)) + base.Foreground(m.theme.subtle).Render(pad(m.ago(item.Time), whenWide))
	return line + base.Render(strings.Repeat(" ", max(0, width-ansi.StringWidth(line))))
}

// alarmChips shows the numbers of active alarms, the worst first
func (m *model) alarmChips(row Row, width int, base lipgloss.Style) string {
	line, used := "", 0
	for i, n := range row.Alarms {
		if n == 0 {
			continue
		}
		label := fmt.Sprintf(" %d %s ", n, severities[i])
		if used+len(label) > width {
			label = fmt.Sprintf(" %d ", n)
		}
		if used+len(label) > width {
			break
		}
		line += m.severityStyle(severities[i]).Background(m.theme.chip).Render(label) + base.Render(" ")
		used += len(label) + 1
	}
	return line
}

// overview has the most important values of a device or group, and the newest items
func (m *model) overview(row Row, d *detail, width, items int) []string {
	t := m.theme
	doc := row.Doc
	if d != nil && d.doc != nil {
		doc = d.doc
	}
	get := func(path string) string { return clean(gjson.GetBytes(doc, path).String()) }
	when := func(path string) string {
		at, err := time.Parse(time.RFC3339, get(path))
		if err != nil {
			return get(path)
		}
		return at.Local().Format("2006-01-02 15:04") + "  " + m.ago(at)
	}
	var lines []string
	add := func(name, value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		for i, part := range wrap(value, max(6, width-14)) {
			if i > 0 {
				name = ""
			}
			lines = append(lines, "  "+fg(t.subtle).Render(pad(name, 11))+" "+part)
		}
	}
	if row.State != "" {
		icon, style := symOff, fg(t.bad)
		if row.On {
			icon, style = symOn, fg(t.good)
		}
		text := style.Render(icon) + " " + row.State
		if at, err := time.Parse(time.RFC3339, get("c8y_Availability.lastMessage")); err == nil {
			text += fg(t.subtle).Render("  last message " + m.ago(at))
		}
		lines = append(lines, "  "+text, "")
	}
	add("ID", row.ID)
	add("Type", get("type"))
	add("Serial", get("c8y_Hardware.serialNumber"))
	add("Model", get("c8y_Hardware.model"))
	add("Firmware", get("c8y_Firmware.name")+" "+get("c8y_Firmware.version"))
	add("Agent", get("c8y_Agent.name")+" "+get("c8y_Agent.version"))
	if n := len(gjson.GetBytes(doc, "c8y_SoftwareList").Array()); n > 0 {
		add("Software", plural(n, "package"))
	}
	add("Notes", get("c8y_Notes"))
	add("Owner", get("owner"))
	add("Created", when("creationTime"))
	add("Updated", when("lastUpdated"))
	var groups []string
	for _, parent := range gjson.GetBytes(doc, "assetParents.references.#.managedObject.name").Array() {
		groups = append(groups, clean(parent.String()))
	}
	add("Groups", strings.Join(groups, ", "))
	if d == nil || !d.loaded || (d.activity.Alarms == nil && d.activity.Operations == nil) {
		return lines
	}
	for _, part := range []struct {
		title string
		s     section
	}{{"Active alarms", alarmsSection}, {"Last operations", operationsSection}} {
		list := d.items(part.s)
		if len(list) == 0 {
			continue
		}
		lines = append(lines, "", "  "+bold.Render(part.title))
		for _, item := range list[:min(items, len(list))] {
			lines = append(lines, " "+m.itemLine(item, false, width))
		}
		if len(list) > items {
			lines = append(lines, "    "+fg(t.subtle).Render(fmt.Sprintf("%d more", len(list)-items)))
		}
	}
	return lines
}

// remotePanel is the panel of devices and device groups
func (m *model) remotePanel(x, width int) []string {
	t, p := m.theme, m.page()
	rows, inner, height := m.panelRows(), width-2, m.frameHeight()-2
	f := frame{color: t.border}
	if len(rows) == 0 {
		return f.draw(nil, width, m.frameHeight())
	}
	var lines []string
	var hints [][2]string
	if len(rows) == 1 {
		row := rows[0]
		f.title = bold.Render(row.Title)
		d := m.details[detailKey{p.list, row.ID}]
		if d != nil && d.loading {
			f.right = m.spinner()
		}
		lines = append([]string{""}, m.overview(row, d, inner-2, 4)...)
		hints = [][2]string{{"enter", "open"}, {"s", "shell"}, {"e", "edit JSON"}}
		if p.list == deviceGroupsList {
			hints = [][2]string{{"enter", "devices"}, {"v", "JSON"}, {"e", "edit JSON"}}
		}
	} else {
		f.title = bold.Render(plural(len(rows), p.rowNoun()))
		lines = []string{""}
		for i, text := range wrap(titles(rows), max(6, inner-2)) {
			if i == 5 {
				lines = append(lines, " "+fg(t.subtle).Render("and more"))
				break
			}
			lines = append(lines, " "+text)
		}
		if p.list == devicesList {
			var total Row
			on := 0
			for _, row := range rows {
				if row.On {
					on++
				}
				for i, n := range row.Alarms {
					total.Alarms[i] += n
				}
			}
			lines = append(lines, "", fmt.Sprintf(" %s %d of %d available", fg(t.good).Render(symOn), on, len(rows)))
			if chips := m.alarmChips(total, inner-2, lipgloss.NewStyle()); chips != "" {
				lines = append(lines, " "+chips)
			}
			hints = [][2]string{{"s", "shell"}, {"o", "operation"}}
		}
	}
	if !m.session.canUpdate() {
		hints = slices.DeleteFunc(hints, func(h [2]string) bool { return h[0] == "s" || h[0] == "o" || h[0] == "e" })
	}
	space := height - 2
	if len(hints) == 0 {
		space = height
	}
	lines = lines[:min(len(lines), max(0, space))]
	if len(hints) > 0 {
		for len(lines) < height-1 {
			lines = append(lines, "")
		}
		line := " "
		for _, h := range hints {
			text := fg(t.accent).Bold(true).Render(h[0]) + " " + fg(t.subtle).Render(h[1])
			m.zone(x+1+ansi.StringWidth(line), m.headLines()+1+len(lines), ansi.StringWidth(text), 1, m.press(h[0]))
			line += text + "   "
		}
		lines = append(lines, line)
	}
	return f.draw(lines, width, m.frameHeight())
}

// ---- popups ----

func (m *model) targetName(rows []Row) string {
	if len(rows) == 1 {
		return rows[0].Title
	}
	return plural(len(rows), "device")
}

// operationWarnings are things which are good to know before an operation is sent
func (m *model) operationWarnings(rows []Row, fragment string) []string {
	var texts []string
	if n := len(notSupported(rows, fragment)); n > 0 {
		text := fmt.Sprintf("%s does not list %s as a supported operation.", rows[0].Title, fragment)
		if len(rows) > 1 {
			text = fmt.Sprintf("%d of %s don't list %s as a supported operation.", n, plural(len(rows), "device"), fragment)
		}
		texts = append(texts, text)
	}
	off := 0
	for _, row := range rows {
		if row.State == "unavailable" {
			off++
		}
	}
	if off > 0 {
		text := rows[0].Title + " is not available now. The operation waits for it."
		if len(rows) > 1 {
			text = fmt.Sprintf("%d of %s are not available now. The operation waits for them.", off, plural(len(rows), "device"))
		}
		texts = append(texts, text)
	}
	return texts
}

func (m *model) warnings(texts []string, width int) []string {
	var lines []string
	for _, text := range texts {
		lines = append(lines, "")
		for i, line := range wrap(clean(text), max(6, width-6)) {
			mark := symWarn + " "
			if i > 0 {
				mark = "  "
			}
			lines = append(lines, "  "+fg(m.theme.accent).Bold(true).Render(mark+line))
		}
	}
	return lines
}

func (m *model) operationLines(width int) []string {
	var lines []string
	for i, kind := range operationKinds {
		label := kind.name
		if kind.fragment != "" {
			label = pad(label, 18) + kind.fragment
		} else {
			label = pad(label, 18) + "opens your editor"
		}
		lines = append(lines, m.pickLine(Group{Name: label}, i == m.opCursor, width))
	}
	if len(m.opTargets) > 1 {
		lines = append(lines, "")
		for _, line := range wrap(titles(m.opTargets), max(6, width-4)) {
			lines = append(lines, "  "+fg(m.theme.subtle).Render(line))
		}
	}
	return append(lines, m.warnings(m.operationWarnings(m.opTargets, operationKinds[m.opCursor].fragment), width)...)
}

func (m *model) shellLines(width int) []string {
	var lines []string
	if len(m.opTargets) > 1 {
		for _, line := range wrap(titles(m.opTargets), max(6, width-4)) {
			lines = append(lines, "  "+fg(m.theme.subtle).Render(line))
		}
	}
	return append(lines, m.warnings(m.operationWarnings(m.opTargets, "c8y_Command"), width)...)
}

// shellInput shows the end of a long command, as the text is changed there
func (m *model) shellInput(width int) string {
	text := m.shell
	if over := ansi.StringWidth(text) - max(4, width-7); over > 0 {
		text = "…" + ansi.TruncateLeft(text, over+1, "")
	}
	return "  " + fg(m.theme.accent).Bold(true).Render("$") + " " + text + fg(m.theme.accent).Render("▏")
}

// previewLines shows what changes
func (m *model) previewLines(preview []string, width int) []string {
	var lines []string
	for _, line := range preview {
		sign, style := " ", fg(m.theme.subtle)
		switch line[0] {
		case '+':
			sign, style = symAdd, fg(m.theme.good)
		case '-':
			sign, style = symRemove, fg(m.theme.bad)
		}
		for i, part := range cut(clean(line[1:]), max(6, width-6)) {
			if i > 0 {
				sign = " "
			}
			lines = append(lines, "  "+style.Render(sign+" "+part))
		}
	}
	return lines
}

// sentLines shows the operations of a job, with the output of the devices
func (m *model) sentLines(j *job, width int) []string {
	t := m.theme
	var lines []string
	for i, s := range j.sent {
		if i > 0 {
			lines = append(lines, "")
		}
		icon, style := m.statusIcon(s.item.Status)
		mark := style.Render(icon)
		if !s.finished() && !m.now().After(j.followUntil) {
			mark = m.spinner()
		}
		lines = append(lines, "  "+mark+" "+bold.Render(s.row.Title)+"  "+style.Render(strings.ToLower(s.item.Status)))
		if reason := gjson.GetBytes(s.item.Doc, "failureReason").String(); reason != "" {
			for _, line := range textLines(reason, width-6) {
				lines = append(lines, "    "+fg(t.bad).Render(line))
			}
		}
		if result := gjson.GetBytes(s.item.Doc, "c8y_Command.result").String(); strings.TrimSpace(result) != "" {
			for _, line := range textLines(result, width-6) {
				lines = append(lines, "    "+line)
			}
		} else if s.item.Status == "SUCCESSFUL" && gjson.GetBytes(s.item.Doc, "c8y_Command").Exists() {
			lines = append(lines, "    "+fg(t.subtle).Render("no output"))
		}
	}
	note := ""
	switch {
	case j.unfinished() == 0:
	case m.now().After(j.followUntil):
		note = "The status is no longer read. The page of the device has the newest one."
	case j.pollErr != nil:
		note = "Could not read the status, trying again: " + clean(j.pollErr.Error())
	default:
		note = "Waiting for the result. You can close this and go on, c shows it again."
	}
	if note != "" {
		lines = append(lines, "")
		for _, line := range wrap(note, max(6, width-4)) {
			lines = append(lines, "  "+fg(t.subtle).Render(line))
		}
	}
	return lines
}

func (m *model) draftLines(width int) []string {
	var lines []string
	for _, line := range wrap(clean(m.draft.err.Error()), max(6, width-4)) {
		lines = append(lines, "  "+fg(m.theme.bad).Render(line))
	}
	return append(lines, "", "  Nothing was sent. Your text is kept until you close this.")
}

func (m *model) itemLines(width int) []string {
	doc := m.item.Doc
	var lines []string
	for _, part := range [][2]string{{"Reason", "failureReason"}, {"Output", "c8y_Command.result"}} {
		if text := gjson.GetBytes(doc, part[1]).String(); strings.TrimSpace(text) != "" {
			lines = append(lines, "  "+bold.Render(part[0]))
			for _, line := range textLines(text, width-6) {
				lines = append(lines, "    "+line)
			}
			lines = append(lines, "")
		}
	}
	var text []string
	for line := range strings.SplitSeq(string(pretty(doc)), "\n") {
		text = append(text, clean(line))
	}
	return append(lines, jsonLines(text, width-4, m.theme)...)
}
