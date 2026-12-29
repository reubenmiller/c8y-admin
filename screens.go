package main

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/tidwall/gjson"
)

// pageRows is the number of lines on the page of a row, without the border and the sections
func (m *model) pageRows() int { return max(1, m.pageHeight()-3-m.headRows()) }

func (m *model) sectionName(s section, d *detail) string {
	count := func(name string, items []Item) string {
		if d == nil || !d.loaded {
			return name
		}
		if s == childrenSection && len(items) > 0 && items[0].Value == moreChildren {
			return fmt.Sprintf("%s %d+", name, len(items))
		}
		if len(items) == activitySize && s != childrenSection && s != identitySection {
			return fmt.Sprintf("%s %d+", name, len(items))
		}
		return fmt.Sprintf("%s %d", name, len(items))
	}
	name := map[section]string{overviewSection: "Overview", alarmsSection: "Alarms", operationsSection: "Operations", eventsSection: "Events",
		measurementsSection: "Measurements", softwareSection: "Software", configurationSection: "Configuration", servicesSection: "Services",
		logsSection: "Logs", accessSection: "Remote access", childrenSection: "Children", identitySection: "External IDs", jsonSection: "JSON"}[s]
	switch s {
	case overviewSection, jsonSection:
		return name
	case eventsSection, measurementsSection, configurationSection, servicesSection, logsSection, accessSection, childrenSection, identitySection:
		if d == nil || d.parts[s] == nil || !d.parts[s].loaded {
			return name
		}
	}
	return count(name, d.items(s))
}

func (d *detail) items(s section) []Item {
	switch {
	case d == nil:
	case s == alarmsSection:
		return d.activity.Alarms
	case s == operationsSection:
		return d.activity.Operations
	case s == softwareSection:
		return d.software
	case d.parts[s] != nil:
		return d.parts[s].items
	}
	return nil
}

// pageFrame draws the page of one row
func (m *model) pageFrame() []string {
	t, o := m.theme, m.open
	d := m.details[o.key]
	inner, top := m.width-2, m.headLines()+1
	f := frame{color: t.accent, title: bold.Render(o.path(inner - 24))}
	if m.popup != noPopup {
		f.color = t.border
	}
	f.right = fg(t.subtle).Render(o.key.list.noun() + " " + clean(o.key.id))
	if d == nil || d.loading {
		f.right = m.spinner() + " " + f.right
	}
	line := " "
	// a small screen has shorter names without numbers, and the smallest only some of the sections
	labels := make([]string, len(o.sections()))
	gap := " "
	for size := range 4 {
		if size > 1 {
			gap = ""
		}
		wide := 1
		for i, s := range o.sections() {
			labels[i] = m.sectionName(s, d)
			if size > 2 {
				labels[i] = m.sectionName(s, nil)
			}
			if size > 0 {
				labels[i] = strings.NewReplacer("Operations", "Ops", "Measurements", "Measure", "Configuration", "Config", "Remote access", "Access", "External IDs", "IDs").Replace(labels[i])
			}
			wide += len(labels[i]) + 2 + len(gap)
		}
		if wide-1 <= inner {
			break
		}
	}
	from, to := tabWindow(labels, slices.Index(o.sections(), o.section), inner, len(gap))
	if from > 0 {
		line = fg(t.subtle).Render("‹")
	}
	for i, s := range o.sections() {
		if i < from || i >= to {
			continue
		}
		label := " " + labels[i] + " "
		m.zone(ansi.StringWidth(line)+1, top, ansi.StringWidth(label), 1, func() tea.Cmd { m.goTo(s); return nil })
		if s == o.section {
			line += lipgloss.NewStyle().Background(t.chip).Foreground(t.accent).Bold(true).Render(label)
		} else {
			line += fg(t.subtle).Render(label)
		}
		line += gap
	}
	if to < len(labels) {
		line += fg(t.subtle).Render("›")
	}
	rows := m.pageRows()
	if v := m.shownTree(); v != nil {
		lines := m.treeLines(v, 1, top+2, inner, rows)
		if d == nil || !d.loaded {
			lines = m.pageBody()
		}
		f.offset, f.total = v.offset, len(v.lines)+2
		return f.draw(append([]string{line, m.filterLine(v, 1, top+1, inner)}, lines...), m.width, m.pageHeight())
	}
	body := m.pageBody()
	head := m.sectionHead(top+1, inner)
	from = max(0, min(o.scroll, len(body)-rows))
	if items := m.pageItems(); len(items) > 0 {
		from = max(0, min(o.cursor-rows/2, len(body)-rows))
		for i := from; i < min(len(items), from+rows); i++ {
			m.zone(1, top+1+len(head)+i-from, inner, 1, func() tea.Cmd { o.cursor = i; return m.pageKey("enter", "") })
		}
	}
	f.offset, f.total = from, len(body)+1+len(head)
	return f.draw(slices.Concat([]string{line}, head, body[from:min(len(body), from+rows)]), m.width, m.pageHeight())
}

// tabWindow returns which names of sections fit in the width, with the open one in the middle
func tabWindow(labels []string, at, width, gap int) (from, to int) {
	size := func(i int) int { return ansi.StringWidth(labels[i]) + 2 + gap }
	all := 1 - gap
	for i := range labels {
		all += size(i)
	}
	if all <= width {
		return 0, len(labels)
	}
	from, to = at, at+1
	room := width - 2 - size(at)
	for more := true; more; {
		more = false
		if to < len(labels) && size(to) <= room {
			room, to, more = room-size(to), to+1, true
		}
		if from > 0 && size(from-1) <= room {
			room, from, more = room-size(from-1), from-1, true
		}
	}
	return from, to
}

// pageBody has all lines of the open section
func (m *model) pageBody() []string {
	t, o, width := m.theme, m.open, m.width-4
	d := m.details[o.key]
	note := func(text string) []string { return []string{"  " + fg(t.subtle).Render(text)} }
	if d == nil || !d.loaded {
		return []string{"  " + m.spinner() + " " + fg(t.subtle).Render("Loading")}
	}
	lines := m.detailError(d)
	if o.section == overviewSection {
		if o.key.list.grid() {
			return append(lines, m.gridOverview(o.key.list, o.row, width)...)
		}
		return append(lines, m.overview(o.row, d, width, 5)...)
	}
	items := m.pageItems()
	if p := d.parts[o.section]; p != nil {
		var quiet emptyNote
		switch {
		case errors.As(p.err, &quiet):
			return note(string(quiet))
		case p.err != nil:
			return []string{"  " + fg(t.bad).Render("Could not load: "+clean(p.err.Error()))}
		case !p.loaded && len(items) == 0:
			return []string{"  " + m.spinner() + " " + fg(t.subtle).Render("Loading")}
		}
	}
	if len(items) == 0 && o.section == softwareSection && o.filtered() {
		return note("No software matches the filter. Escape removes it.")
	}
	spec := o.section.spec()
	if len(items) == 0 && len(lines) == 0 && spec.empty != "" {
		return note(spec.empty)
	}
	if len(items) == 0 && len(lines) == 0 {
		return note(map[section]string{alarmsSection: "No active alarms", eventsSection: "No events", servicesSection: "No services",
			operationsSection: fmt.Sprintf("No operations in the last %d days", activityDays),
			softwareSection:   "The device does not list its software"}[o.section])
	}
	// the cursor is on an item, so an error stays above the items only when there are none
	if len(items) == 0 {
		return lines
	}
	lines = nil
	for i, item := range items {
		if o.section == softwareSection {
			lines = append(lines, m.softwareLine(item, i == o.cursor, m.width-2))
			continue
		}
		if o.section == eventsSection {
			lines = append(lines, m.eventLine(item, i == o.cursor, m.width-2, ""))
			continue
		}
		if spec.line != nil {
			lines = append(lines, spec.line(m, &item, i == o.cursor, m.width-2))
			continue
		}
		lines = append(lines, m.itemLine(item, i == o.cursor, m.width-2))
	}
	return lines
}

func (m *model) detailError(d *detail) []string {
	if d.err == nil {
		return nil
	}
	var lines []string
	for _, text := range wrap("Could not load everything: "+clean(d.err.Error())+". Press r to try again.", max(6, m.width-6)) {
		lines = append(lines, "  "+fg(m.theme.bad).Render(text))
	}
	return lines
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
	switch strings.ToUpper(status) {
	case "SUCCESSFUL", "UP", "ACCEPTED", "ENABLED", "ACTIVE":
		return symYes, fg(m.theme.good)
	case "FAILED", "DOWN", "BLOCKED", "CANCELED", "CANCELLED":
		return symNo, fg(m.theme.bad)
	case "EXECUTING", "IN_PROGRESS", "PENDING_ACCEPTANCE":
		return symSome, fg(m.theme.accent)
	case "EXECUTING_WITH_ERRORS":
		return symSome, fg(m.theme.bad)
	case "DISABLED":
		return symOff, fg(m.theme.bad)
	case "CRITICAL", "MAJOR", "MINOR", "WARNING":
		return symWarn, m.severityStyle(status)
	}
	return "·", fg(m.theme.subtle)
}

// valueWidths are the columns of valueLine for a software
func valueWidths(width int) (name, version, kind int) {
	kind = 14
	if width < 60 {
		kind = 0
	}
	name = max(8, min(50, (width-kind-6)*55/100))
	return name, max(8, min(40, width-kind-name-6)), kind
}

func (m *model) valueNames(width int) string {
	name, version, kind := valueWidths(width)
	return fg(m.theme.subtle).Render(pad("  "+pad("Name", name)+" "+pad("Version", version)+" "+pad("Type", kind), width))
}

// softwareLine is one installed software
func (m *model) softwareLine(item Item, cursor bool, width int) string {
	base, bar := lipgloss.NewStyle(), " "
	if cursor {
		base, bar = base.Background(m.theme.row), symBar
	}
	name, version, kind := valueWidths(width)
	return padStyled(base.Foreground(m.theme.accent).Render(bar)+base.Render(" "+pad(item.Title, name)+" ")+base.Bold(true).Render(pad(item.Value, version))+
		base.Foreground(m.theme.subtle).Render(" "+pad(item.Kind, kind)), width, base)
}

// valueLine is one series of measurements. A heading has the name of the last column
func (m *model) valueLine(item Item, cursor bool, width int, heading string) string {
	base, bar := lipgloss.NewStyle(), " "
	if cursor {
		base, bar = base.Background(m.theme.row), symBar
	}
	subtle := base.Foreground(m.theme.subtle)
	chart, valueWide, whenWide := 0, 18, 13
	if item.Values != nil {
		chart = max(0, min(40, width-70))
	}
	when := m.ago(item.Time)
	if heading != "" {
		// the column of the small chart is there as soon as the values are
		chart, when = max(0, min(40, width-70)), heading
		subtle = base.Foreground(m.theme.subtle)
	}
	if width < 60 || (item.Time.IsZero() && heading == "") {
		whenWide = 0
	}
	name := max(8, min(64, width-valueWide-whenWide-chart-6))
	title, value := base, base.Bold(true)
	if heading != "" {
		title, value = subtle, subtle
	}
	line := base.Foreground(m.theme.accent).Render(bar) + base.Render(" ") + title.Render(pad(item.Title, name)) + base.Render(" ") + value.Render(pad(item.Value, valueWide))
	if heading != "" && chart > 0 {
		line += subtle.Render(" "+pad("", chart)) + base.Render("  ")
	} else if chart > 0 {
		line += base.Foreground(m.theme.info).Render(" "+sparkline(item.Values, chart)) + base.Render("  ")
	}
	line += subtle.Render(pad(when, whenWide))
	return padStyled(line, width, base)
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
	add("Parent", get("deviceParents.references.0.managedObject.name")) // the direct one comes first
	if d == nil || !d.loaded || (d.activity.Alarms == nil && d.activity.Operations == nil) {
		return lines
	}
	for _, part := range []struct {
		title string
		s     section
	}{{"Active alarms", alarmsSection}, {"Last operations", operationsSection}} {
		list := d.items(part.s)
		if len(list) == 0 || (part.s == operationsSection && m.operationsHeight() > 0) {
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
	if branch, ok := p.branch(); ok && len(p.marked) == 0 {
		f.title = bold.Render(branch.Title)
		lines = m.branchPanel(branch.Title, inner-2, height-2)
		hints = [][2]string{{"enter", "fold"}, {"x", "actions for all"}}
	} else if len(rows) == 1 {
		row := rows[0]
		f.title = bold.Render(row.Title)
		d := m.details[detailKey{p.list, row.ID}]
		if d != nil && d.loading {
			f.right = m.spinner()
		}
		if p.list.grid() {
			lines = append([]string{""}, m.gridOverview(p.list, row, inner-2)...)
		} else {
			lines = append([]string{""}, m.overview(row, d, inner-2, 4)...)
		}
		hints = [][2]string{{"enter", m.enterLabel()}, {"x", "actions"}, {"v", "JSON"}}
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
		} else if p.list.grid() {
			lines = append(lines, "")
			lines = append(lines, m.stateCounts(rows)...)
		}
		hints = [][2]string{{"x", "actions"}, {"esc", "clear the selection"}}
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

func (m *model) targetName(target opTarget) string {
	if target.group {
		return "the devices of " + target.rows[0].Title
	}
	return quote(target.rows, "device")
}

// operationWarnings are things which are good to know before an operation is sent
func (m *model) operationWarnings(rows []Row, fragment string) []string {
	var texts []string
	// a row of "send again" does not have the JSON of the device
	rows = slices.DeleteFunc(slices.Clone(rows), func(row Row) bool { return row.Doc == nil })
	if len(rows) == 0 {
		return nil
	}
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

func (m *model) shellLines(width int) []string {
	if m.opTarget.group {
		return nil
	}
	var lines []string
	if len(m.opTarget.rows) > 1 {
		lines = m.rowLines(m.opTarget.rows, width, "  ")
		for i := range lines {
			lines[i] = fg(m.theme.subtle).Render(lines[i])
		}
	}
	return append(lines, m.warnings(m.operationWarnings(m.opTarget.rows, "c8y_Command"), width)...)
}

// rowLines names the rows, but not hundreds of them
func (m *model) rowLines(rows []Row, width int, indent string) []string {
	const most = 40
	// alarms and events often have the same text
	var names []string
	count := map[string]int{}
	for _, row := range rows {
		if count[row.Title] == 0 {
			names = append(names, row.Title)
		}
		count[row.Title]++
	}
	shown := 0
	for i, name := range names[:min(most, len(names))] {
		shown += count[name]
		if n := count[name]; n > 1 {
			names[i] = fmt.Sprintf("%s (%d times)", name, n)
		}
	}
	text := strings.Join(names[:min(most, len(names))], ", ")
	if shown < len(rows) {
		text += fmt.Sprintf(" and %d more", len(rows)-shown)
	}
	var lines []string
	for _, line := range wrap(text, max(6, width-len(indent)-2)) {
		lines = append(lines, indent+line)
	}
	return lines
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

// stateCounts shows how many of the rows have each state
func (m *model) stateCounts(rows []Row) []string {
	count := map[string]int{}
	var states []string
	for _, row := range rows {
		if row.State == "" {
			continue
		}
		if count[row.State]++; count[row.State] == 1 {
			states = append(states, row.State)
		}
	}
	var lines []string
	for _, state := range states {
		icon, style := m.statusIcon(state)
		lines = append(lines, " "+style.Render(icon)+fmt.Sprintf(" %d %s", count[state], stateText(state)))
	}
	return lines
}

func stateText(state string) string { return strings.ToLower(strings.ReplaceAll(state, "_", " ")) }

// gridOverview has the values of a row, first the ones of the columns
func (m *model) gridOverview(l list, row Row, width int) []string {
	t, spec := m.theme, l.spec()
	if l.isUsage() {
		return m.usageOverview(l, row, width)
	}
	var lines []string
	wide := 12
	if width > 50 {
		wide = 17
	}
	add := func(name, value string) {
		if value = strings.TrimSpace(value); value == "" {
			return
		}
		for i, line := range wrap(clean(value), max(6, width-wide-3)) {
			if i > 0 {
				name = ""
			}
			if i == 6 {
				lines = append(lines, strings.Repeat(" ", wide+3)+fg(t.subtle).Render("..."))
				break
			}
			lines = append(lines, "  "+fg(t.subtle).Render(pad(name, wide))+" "+line)
		}
	}
	doc := gjson.ParseBytes(row.Doc)
	if row.State != "" {
		icon, style := m.statusIcon(row.State)
		lines = append(lines, "  "+style.Render(icon)+" "+stateText(row.State), "")
	}
	if len(row.Title) > width/2 {
		add(spec.cols[0], row.Title)
	}
	same := func(text string) string { return strings.ToLower(strings.ReplaceAll(text, "_", " ")) }
	shown := map[string]bool{same(row.Title): true, same(row.ID): true, same(row.State): true, same(spec.typed): true}
	for i, cell := range row.Cells {
		if i+1 < len(spec.cols) && !shown[same(cell)] && cell != shortAck {
			add(spec.cols[i+1], cell)
			shown[same(cell)] = true
		}
	}
	names := map[string]string{"creationTime": "Created", "lastUpdated": "Updated", "owner": "Owner", "type": "Type", "count": "Count", "contextPath": "Path", "key": "Key", "creationRamp": "Ramp", "description": "Description", "status": "Status",
		"firstOccurrenceTime": "First seen", "deviceId": "Device ID", "bulkOperationId": "Bulk operation"}
	if l == profilesList {
		last := ""
		entries := profileEntries(row.Doc)
		for _, e := range entries {
			label := ""
			if e.kind != last {
				label, last = map[string]string{"firmware": "Firmware", "software": "Software", "configuration": "Config"}[e.kind], e.kind
			}
			add(label, e.text())
		}
		if len(entries) == 0 {
			add("Installs", "nothing yet")
		}
	}
	if !row.Time.IsZero() {
		add(spec.cols[len(spec.cols)-1], row.Time.Local().Format("2006-01-02 15:04")+"  "+m.ago(row.Time))
	}
	add("ID", row.ID)
	doc.ForEach(func(key, value gjson.Result) bool {
		text := strings.TrimSpace(clean(value.String()))
		name := key.String()
		if value.IsObject() || value.IsArray() || name == "self" || name == "id" || name == "time" || name == "startDate" || name == "groupId" || shown[same(text)] || (len(text) > 9 && strings.Contains(row.Title, text)) {
			return true
		}
		if value.Type == gjson.Number && len(text) > 12 && strings.Contains(text, ".") {
			text = strconv.FormatFloat(value.Num, 'g', 6, 64)
		}
		if other := names[name]; other == "" {
			name = fieldName(name)
		} else {
			name = other
			if !row.Time.IsZero() && name == spec.cols[len(spec.cols)-1] {
				return true // the time of the row
			}
		}
		if at, err := time.Parse(time.RFC3339, text); err == nil {
			text = at.Local().Format("2006-01-02 15:04") + "  " + m.ago(at)
		}
		add(clean(name), text)
		return true
	})
	return lines
}

// fieldName makes a label of the name of a field: failureReason is Failure reason. Names of
// fragments stay as they are
func fieldName(name string) string {
	if strings.ContainsAny(name, "_.- ") || name == "" || name[0] < 'a' || name[0] > 'z' {
		return name
	}
	var out strings.Builder
	out.WriteString(strings.ToUpper(name[:1]))
	for i, r := range name[1:] {
		if r >= 'A' && r <= 'Z' && !(name[i] >= 'A' && name[i] <= 'Z') {
			out.WriteByte(' ')
			r += 'a' - 'A'
		}
		out.WriteRune(r)
	}
	return out.String()
}

func (m *model) draftLines(width int) []string {
	var lines []string
	for _, line := range wrap(clean(m.draft.err.Error()), max(6, width-4)) {
		lines = append(lines, "  "+fg(m.theme.bad).Render(line))
	}
	return append(lines, "", "  Nothing was sent. Your text is kept until you close this.")
}

// itemHead is the output of an operation, above its JSON
func (m *model) itemHead(width int) []string {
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
	return lines
}
