package main

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// splitWidth is needed for the list and the panel next to each other
const splitWidth = 96

func (m *model) split() bool { return m.width >= splitWidth }

// headLines are the tabs, with an empty line if there is enough space
func (m *model) headLines() int {
	if m.height >= 20 {
		return 2
	}
	return 1
}

// frameHeight is the space between the tabs, and the status and key lines
func (m *model) frameHeight() int { return max(5, m.height-m.headLines()-2) }

// listRows is the number of rows in the list, without the border, the search and the column names
func (m *model) listRows() int { return m.frameHeight() - 4 }

func (m *model) panelWidth() int {
	if !m.split() {
		return m.width
	}
	return max(36, min(m.width*38/100, 56))
}

func (m *model) View() tea.View {
	m.zones = nil
	lines := []string{m.tabLine()}
	if m.headLines() > 1 {
		lines = append(lines, "")
	}
	switch {
	case m.focus == onPage:
		lines = append(lines, m.pageFrame()...)
	case m.split():
		listWidth := m.width - m.panelWidth()
		list := m.listFrame(listWidth)
		lines = append(lines, beside(list, m.panelFrame(listWidth, m.panelWidth()))...)
	case m.focus == onPanel:
		lines = append(lines, m.panelFrame(0, m.width)...)
	default:
		lines = append(lines, m.listFrame(m.width)...)
	}
	lines = append(lines, m.statusLine())
	if m.popup != noPopup {
		m.zones = nil
		lines = m.drawPopup(lines)
	}
	lines = append(lines, m.keyLine(len(lines)))

	lines = lines[:min(len(lines), max(1, m.height))]
	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], m.width, "")
	}
	v := tea.NewView(strings.Join(lines, "\n"))
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.WindowTitle = "c8y admin"
	return v
}

func (m *model) zone(x, y, w, h int, do func() tea.Cmd) {
	m.zones = append(m.zones, zone{x, y, w, h, do})
}

// press is for zones which do the same as a key
func (m *model) press(key string) func() tea.Cmd { return func() tea.Cmd { return m.key(key, "") } }

func (m *model) spinner() string { return fg(m.theme.accent).Render(spinner[m.spin%len(spinner)]) }

func (m *model) badge(text string, style lipgloss.Style) string {
	return style.Bold(true).Render(" " + text + " ")
}

// ---- tabs ----

func (m *model) tabLine() string {
	t := m.theme
	line := " "
	// the numbers are left out if they don't fit
	total := 24
	for _, p := range m.pages {
		total += len(p.title()) + 9
	}
	for i, p := range m.pages {
		label := p.title()
		if p.loaded && total <= m.width {
			label += " " + p.count()
		}
		width := ansi.StringWidth(label) + 2
		m.zone(ansi.StringWidth(line), 0, width, 1, func() tea.Cmd { return m.show(p.list) })
		if p.list == m.list {
			line += m.badge(label, lipgloss.NewStyle().Background(t.accent).Foreground(t.onAccent))
		} else {
			line += fg(t.subtle).Render(" " + label + " ")
		}
		if i < len(m.pages)-1 {
			line += " "
		}
	}

	mode := strings.ToUpper(m.session.modeName())
	badge := lipgloss.NewStyle().Background(t.chip).Foreground(t.accent)
	switch {
	case !m.session.canUpdate():
		mode += " read-only"
		badge = badge.Foreground(t.good)
	case !m.session.canDelete():
		mode += " no removing"
	}
	session := m.badge(mode, badge)
	if m.session.Dry {
		session = m.badge("DRY RUN", lipgloss.NewStyle().Background(t.info).Foreground(t.onAccent)) + " " + session
	}
	// the host is long, so it is the first to go
	host := strings.TrimPrefix(strings.TrimPrefix(m.session.Host, "https://"), "http://")
	for _, parts := range [][]string{{host, m.session.Tenant, m.session.User}, {m.session.Tenant, m.session.User}, {m.session.Tenant}, nil} {
		right := session + " "
		if parts != nil {
			right = fg(t.subtle).Render(clean(strings.Join(parts, "  "))) + "  " + right
		}
		if gap := m.width - ansi.StringWidth(line) - ansi.StringWidth(right); gap > 0 {
			return line + strings.Repeat(" ", gap) + right
		}
	}
	return line
}

// ---- list ----

func (m *model) listFrame(width int) []string {
	t, p := m.theme, m.page()
	inner := width - 2
	rows := m.listRows()
	f := frame{color: t.border, offset: p.offset, total: 0}
	if m.focus != onPanel && m.popup == noPopup {
		f.color = t.accent
	}
	f.title = bold.Render(p.title())
	count := fmt.Sprintf("%d of %d", len(p.shown), len(p.all))
	if len(p.shown) == len(p.all) {
		count = p.count()
	}
	if n := len(p.marked); n > 0 {
		hidden := n
		for _, row := range p.shown {
			if p.isMarked(row.ID) {
				hidden--
			}
		}
		text := fmt.Sprintf("%d selected", n)
		if hidden > 0 {
			text += fmt.Sprintf(", %d not shown", hidden)
		}
		f.title += "  " + fg(t.accent).Bold(true).Render(text)
	}
	f.right = fg(t.subtle).Render(count)
	if p.loading || p.searching {
		f.right = m.spinner() + " " + f.right
	}

	top := m.headLines() + 1
	lines := []string{m.searchLine(inner, top)}
	c := m.columns(inner)
	lines = append(lines, fg(t.subtle).Render(pad("     "+pad(c.names[0], c.title)+c.gap(c.name)+pad(c.names[1], c.name)+c.gap(c.groups)+pad(c.names[2], c.groups), inner)))

	first := top + 2
	switch {
	case !p.loaded && p.loadErr != nil:
		lines = append(lines, "", "  "+fg(t.bad).Render("Could not load the list. Press r to try again."))
	case p.waiting():
		lines = append(lines, "", "  "+m.spinner()+" "+fg(t.subtle).Render("Loading "+strings.ToLower(p.title())))
	case len(p.shown) == 0:
		text := fmt.Sprintf("No %s matches", p.rowNoun())
		if len(p.all) == 0 && p.search == "" && p.only == nil {
			text = fmt.Sprintf("There are no %ss", p.rowNoun())
		}
		lines = append(lines, "", "  "+fg(t.subtle).Render(text))
	default:
		f.total = len(p.shown)
		// the first two lines are not part of what is scrolled
		f.total += 2
		words := strings.Fields(strings.ToLower(p.search))
		for i := p.offset; i < min(len(p.shown), p.offset+rows); i++ {
			lines = append(lines, m.row(p, i, c, words, inner))
			m.zone(0, first+i-p.offset, width, 1, func() tea.Cmd { return m.clickRow(i, false) })
			m.zone(0, first+i-p.offset, 5, 1, func() tea.Cmd { return m.clickRow(i, true) })
		}
	}
	return f.draw(lines, width, m.frameHeight())
}

func (m *model) clickRow(i int, mark bool) tea.Cmd {
	p := m.page()
	if !m.leavePanel() {
		return m.notify(noticeInfo, "First apply the changes with enter, or discard them with escape")
	}
	if i < len(p.shown) {
		m.focus, m.notice, p.cursor = onList, "", i
		if mark {
			p.toggleMark(p.shown[i])
		}
	}
	return nil
}

func (m *model) searchLine(width, y int) string {
	t, p := m.theme, m.page()
	line := " " + fg(t.subtle).Render("/") + " "
	hint := "name, email or state"
	if p.list == tenantsList {
		hint = "tenant, company, domain or state"
	}
	if p.list == devicesList {
		hint = "name, type, serial number or id"
	}
	if p.list == deviceGroupsList {
		hint = "name, type or id"
	}
	switch {
	case m.focus == onSearch && m.popup == noPopup:
		line = " " + fg(t.accent).Bold(true).Render("/") + " " + p.search + fg(t.accent).Render("▏")
		if p.search == "" {
			line += fg(t.subtle).Render(hint)
		}
	case p.search != "":
		line += bold.Render(p.search)
	default:
		line += fg(t.subtle).Render("search")
	}
	m.zone(1, y, width, 1, func() tea.Cmd {
		if m.leavePanel() {
			m.focus = onSearch
		}
		return nil
	})
	if p.only != nil {
		chip := lipgloss.NewStyle().Background(t.chip)
		right := chip.Foreground(t.subtle).Render(" "+p.groupNoun()+" ") + chip.Foreground(t.accent).Bold(true).Render(p.only.Label()) +
			chip.Foreground(t.subtle).Render(" "+symNo+" ")
		x := max(4, width-ansi.StringWidth(right)-1)
		line = pad(line, x) + right
		m.zone(x+1, y, ansi.StringWidth(right), 1, func() tea.Cmd { return p.showOnly(nil) })
	}
	return line
}

type columns struct {
	names               [3]string
	title, name, groups int
}

func (c columns) gap(next int) string {
	if next > 0 {
		return "  "
	}
	return ""
}

// columns shares the width. User names are often email addresses, so they get the most
func (m *model) columns(width int) columns {
	p := m.page()
	c := columns{names: [3]string{"User", "Name", "Groups"}}
	if p.list == tenantsList {
		c.names = [3]string{"Tenant", "Company", "Applications"}
	}
	if p.list == devicesList {
		c.names = [3]string{"Device", "Type", "Active alarms"}
	}
	if p.list == deviceGroupsList {
		c.names = [3]string{"Group", "Type", "ID"}
	}
	rest := max(1, width-6)
	c.title = min(rest, max(8, min(p.titleWide, max(12, rest*45/100))))
	rest -= c.title + 2
	if rest >= 8 && p.nameWide > 0 {
		c.name = min(rest, max(7, min(p.nameWide, rest*45/100)))
		rest -= c.name + 2
	}
	if rest >= 8 {
		c.groups = rest
	}
	return c
}

func (m *model) row(p *page, i int, c columns, words []string, width int) string {
	t, row := m.theme, p.shown[i]
	base := lipgloss.NewStyle()
	bar := " "
	if i == p.cursor {
		base = base.Background(t.row)
		bar = symBar
	}
	barColor := t.accent
	if m.focus == onPanel {
		barColor = t.subtle
	}
	text := base
	if (!row.On && !p.list.remote()) || p.stale() {
		text = base.Foreground(t.subtle)
	}
	mark := base.Render("  ")
	if p.isMarked(row.ID) {
		mark = base.Foreground(t.accent).Bold(true).Render(symYes + " ")
		text = text.Bold(true)
	}
	state := base.Foreground(t.good).Render(symOn)
	if !row.On {
		state = base.Foreground(t.bad).Render(symOff)
	}
	if p.list.remote() && row.State == "" {
		state = base.Foreground(t.subtle).Render("·")
	}
	if m.busy(p.list, row.ID) {
		state = base.Foreground(t.accent).Render(spinner[m.spin%len(spinner)])
	}
	cell := func(s string, w int, style lipgloss.Style) string {
		if w <= 0 {
			return ""
		}
		return highlight(pad(s, w), words, style, style.Foreground(t.accent).Underline(true))
	}
	last := ""
	switch {
	case p.list == devicesList:
		last = m.alarmChips(row, c.groups, base)
	case p.list == deviceGroupsList:
		last = cell(row.ID, c.groups, base.Foreground(t.subtle))
	default:
		last = m.chips(p, row.ID, c.groups, base)
	}
	line := base.Foreground(barColor).Render(bar) + mark + state + base.Render(" ") + cell(row.Title, c.title, text) +
		base.Render(c.gap(c.name)) + cell(row.Name, c.name, text.Bold(false)) + base.Render(c.gap(c.groups)) +
		last
	return line + base.Render(strings.Repeat(" ", max(0, width-ansi.StringWidth(line))))
}

// hue is the color of a group. It is the same in each row
func (m *model) hue(p *page, id string) lipgloss.Style {
	i := slices.IndexFunc(p.groups, func(g Group) bool { return g.ID == id })
	return fg(m.theme.hues[max(0, i)%len(m.theme.hues)])
}

// chips shows the groups of a row, as many as fit
func (m *model) chips(p *page, id string, width int, base lipgloss.Style) string {
	if width <= 0 {
		return ""
	}
	subtle := base.Foreground(m.theme.subtle)
	ids, ok := p.member[id]
	switch {
	case p.memberErr[id] != nil:
		return subtle.Render(pad("not loaded", width))
	case !ok:
		return subtle.Render("···")
	}
	var labels, hues []string
	for _, g := range p.groups {
		if slices.Contains(ids, g.ID) {
			labels = append(labels, g.Label())
			hues = append(hues, g.ID)
		}
	}
	// e.g. an application of another tenant, which is not in the own list
	other := max(0, len(ids)-len(labels))
	line, used := "", 0
	for i, label := range labels {
		left := len(labels) - i - 1 + other
		space := width - used
		if left > 0 {
			space -= 4 // for the number of the others
		}
		w := ansi.StringWidth(label) + 2
		if w > space && (i > 0 || space < 6) {
			return line + subtle.Render(fmt.Sprintf("+%d", left+1))
		}
		line += m.hue(p, hues[i]).Background(m.theme.chip).Render(" "+ansi.Truncate(label, space-2, "…")+" ") + base.Render(" ")
		used += min(w, space) + 1
	}
	if other > 0 && len(p.groups) > 0 {
		line += subtle.Render(fmt.Sprintf("+%d", other))
	}
	return line
}

// ---- panel ----

func (m *model) panelFrame(x, width int) []string {
	if m.list.remote() {
		return m.remotePanel(x, width)
	}
	t, p := m.theme, m.page()
	rows := m.panelRows()
	inner := width - 2
	height := m.frameHeight() - 2
	f := frame{color: t.border}
	focused := m.focus == onPanel
	if focused && m.popup == noPopup {
		f.color = t.accent
	}
	if len(rows) == 0 {
		return f.draw(nil, width, m.frameHeight())
	}
	head := m.panelHead(p, rows, inner)
	if len(head)+6 > height {
		head = head[:0] // a small terminal: the title is enough
	}
	f.title = bold.Render(rows[0].Title)
	if len(rows) > 1 {
		f.title = bold.Render(plural(len(rows), p.rowNoun()))
	}

	// the title of the groups, or what is typed to filter them
	section := strings.ToUpper(p.groupNoun()[:1]) + p.groupNoun()[1:] + "s"
	filter := " " + bold.Render(section)
	if focused {
		filter += "  " + fg(t.accent).Render("/ ") + m.groups.filter + fg(t.accent).Render("▏")
		if m.groups.filter == "" {
			filter += fg(t.subtle).Render("type to filter")
		}
	} else if m.session.canUpdate() {
		filter = pad(filter, inner-7) + fg(t.subtle).Render("g edit")
	}
	lines := append(head, filter)
	y := m.headLines() + 1
	m.zone(x+1, y+len(lines)-1, inner, 1, m.focusPanel)

	var buttons []string
	if len(m.want) > 0 && focused {
		buttons = []string{"", m.panelButtons(x+1, y+height-1, inner)}
	}
	space := max(1, height-len(lines)-len(buttons))
	known, err := p.known(rows)
	busy := m.anyBusy(p.list, rows)
	groups := m.panelGroups()
	switch {
	case busy:
		lines = append(lines, " "+m.spinner()+" "+fg(t.subtle).Render("Changing..."))
	case err != nil:
		for _, line := range wrap("Could not load: "+clean(err.Error()), max(6, inner-2)) {
			lines = append(lines, " "+fg(t.bad).Render(line))
		}
	case known < len(rows) && !focused && len(p.reading) == 0:
		lines = append(lines, " "+fg(t.subtle).Render(fmt.Sprintf("Press g to load them for %s", plural(len(rows), p.rowNoun()))))
	case known < len(rows):
		text := "Loading"
		if len(rows) > 1 {
			text = fmt.Sprintf("Loading %d of %d", known, len(rows))
		}
		lines = append(lines, " "+m.spinner()+" "+fg(t.subtle).Render(text))
	case len(groups) == 0:
		lines = append(lines, " "+fg(t.subtle).Render(fmt.Sprintf("No %s matches", p.groupNoun())))
	default:
		cursor := 0
		if focused {
			cursor = m.groups.cursor
		}
		from := max(0, min(cursor-space/2, len(groups)-space))
		for i := from; i < min(len(groups), from+space); i++ {
			m.zone(x+1, y+len(lines), inner, 1, func() tea.Cmd {
				if cmd := m.focusPanel(); m.focus != onPanel {
					return cmd
				}
				// the order is the same with and without the focus
				m.groups.cursor = i
				return m.toggleGroup(groups[i])
			})
			lines = append(lines, m.groupLine(p, rows, groups[i], focused && i == cursor, inner))
		}
	}
	for len(lines) < height-len(buttons) {
		lines = append(lines, "")
	}
	return f.draw(append(lines[:height-len(buttons)], buttons...), width, m.frameHeight())
}

func (m *model) focusPanel() tea.Cmd {
	if m.focus == onPanel {
		return nil
	}
	m.notice = ""
	return m.openPanel()
}

// panelHead has the details above the groups
func (m *model) panelHead(p *page, rows []Row, width int) []string {
	t := m.theme
	dot := func(on bool) string {
		if on {
			return fg(t.good).Render(symOn)
		}
		return fg(t.bad).Render(symOff)
	}
	if len(rows) == 1 {
		row := rows[0]
		lines := []string{""}
		for i, text := range []string{row.Name, row.Extra} {
			if text != "" && text != row.Title {
				style := lipgloss.NewStyle()
				if i > 0 {
					style = fg(t.subtle)
				}
				lines = append(lines, " "+style.Render(ansi.Truncate(text, width-2, "…")))
			}
		}
		return append(lines, " "+dot(row.On)+" "+p.stateName(row.On), "")
	}
	on := 0
	var names []string
	for _, row := range rows {
		names = append(names, row.Title)
		if row.On {
			on++
		}
	}
	lines := []string{""}
	text := wrap(strings.Join(names, ", "), max(6, width-2))
	for i, line := range text {
		if i == 2 && len(text) > 3 {
			lines = append(lines, " "+fg(t.subtle).Render("and more"))
			break
		}
		lines = append(lines, " "+line)
	}
	state := ""
	if on > 0 {
		state = fmt.Sprintf(" %s %d %s", dot(true), on, p.stateName(true))
	}
	if on < len(rows) {
		state += fmt.Sprintf(" %s %d %s", dot(false), len(rows)-on, p.stateName(false))
	}
	return append(lines, state, "")
}

func (m *model) groupLine(p *page, rows []Row, g Group, cursor bool, width int) string {
	t := m.theme
	base := lipgloss.NewStyle()
	bar := " "
	if cursor {
		base, bar = base.Background(t.row), symBar
	}
	in := p.membersIn(rows, g.ID)
	icon, note, text := "·", "", base.Foreground(t.subtle)
	style := text
	switch {
	case in == len(rows):
		icon, text, style = symYes, base, base.Foreground(t.good)
	case in > 0:
		icon, text, style = symSome, base, base.Foreground(t.good)
		note = fmt.Sprintf("%d of %d", in, len(rows))
	}
	if want, changed := m.want[g.ID]; changed && m.focus == onPanel {
		icon, note, style = symAdd, "add", base.Foreground(t.good).Bold(true)
		n := len(rows) - in
		if !want {
			icon, note, style = symRemove, "remove", base.Foreground(t.bad).Bold(true)
			n = in
		}
		if len(rows) > 1 {
			note += fmt.Sprintf(" %d", n)
		}
		text = base.Bold(true)
	}
	name := pad(g.Label(), width-5-ansi.StringWidth(note))
	return base.Foreground(t.accent).Render(bar) + style.Render(icon) + base.Render(" ") + text.Render(name) +
		style.Render(" "+note+" ")
}

func (m *model) panelButtons(x, y, width int) string {
	line := " "
	for _, b := range []struct {
		label, key string
		main       bool
	}{{"Review " + plural(len(m.want), "change") + " ⏎", "enter", true}, {"Discard esc", "", false}} {
		text := m.button(b.label, b.main)
		do := m.press(b.key)
		if b.key == "" {
			do = func() tea.Cmd { m.want = map[string]bool{}; return nil }
		}
		m.zone(x+ansi.StringWidth(line), y, ansi.StringWidth(text), 1, do)
		line += text + " "
	}
	return ansi.Truncate(line, width, "")
}

func (m *model) button(label string, main bool) string {
	style := lipgloss.NewStyle().Background(m.theme.chip)
	if main {
		style = lipgloss.NewStyle().Background(m.theme.accent).Foreground(m.theme.onAccent).Bold(true)
	}
	return style.Render("  " + label + "  ")
}

// ---- status and keys ----

func (m *model) statusLine() string {
	t := m.theme
	j := m.current()
	switch {
	case m.quitting:
		return " " + m.spinner() + " Finishing the current change before leaving. Ctrl+C again leaves now"
	case m.preparing != "":
		return " " + m.spinner() + " " + ansi.Truncate(clean(m.preparing), max(0, m.width-4), "…")
	case m.notice != "" && m.noticeKind == noticeError:
		return " " + fg(t.bad).Bold(true).Render(symNo+" ") + fg(t.bad).Render(ansi.Truncate(m.notice, m.width-4, "…"))
	case m.notice != "" && m.noticeKind == noticeGood:
		return " " + fg(t.good).Bold(true).Render(symYes+" ") + ansi.Truncate(m.notice, m.width-4, "…")
	case m.notice != "":
		return " " + fg(t.info).Render(ansi.Truncate(m.notice, m.width-2, "…"))
	case j != nil:
		text := j.commands[min(len(j.errs), len(j.commands)-1)].Sentence()
		if len(j.commands) > 1 {
			text += fmt.Sprintf(" (%d of %d)", min(len(j.errs)+1, len(j.commands)), len(j.commands))
		}
		if j.state == jobChecking {
			text = "Checking the result: " + j.sentence()
		}
		waiting := 0
		for _, other := range m.jobs {
			if other.state == jobWaiting {
				waiting++
			}
		}
		if waiting > 0 {
			text += fmt.Sprintf(", %d more waiting", waiting)
		}
		return " " + m.spinner() + " " + ansi.Truncate(text, max(0, m.width-4), "…")
	}
	return ""
}

func (m *model) keyLine(y int) string {
	t, p := m.theme, m.page()
	var keys []string // the key, then what it does
	last := []string{"?", "help"}
	switch {
	case m.quitting:
		return ""
	case m.popup == pickPopup:
		keys, last = []string{"enter", "choose", "type", "filter", "esc", "close"}, nil
	case m.popup == confirmPopup:
		keys, last = []string{"y", "apply", "esc", "cancel", "c", "show commands"}, nil
		if m.showCommands {
			keys[5] = "hide commands"
		}
	case m.popup == changesPopup:
		keys, last = []string{"esc", "close", "c", "show commands"}, nil
		if m.showCommands {
			keys[3] = "hide commands"
		}
		if slices.ContainsFunc(m.jobs, func(j *job) bool { return j.state == jobFailed && !j.retried && len(j.open) > 0 }) {
			keys = append(keys, "r", "try again")
		}
		if m.current() != nil {
			keys = append(keys, "x", "stop")
		}
	case m.openTree() != nil:
		v := m.openTree()
		if v.typing {
			keys, last = []string{"type", "name  -hide  =value", "enter", "keep", "esc", "clear", "↑↓", "move"}, nil
			break
		}
		keys = []string{"/", "filter", "enter", "fold", "z", "fold all", "-", "hide", "+", "only this", "y", "copy", "p", "copy path"}
		last = []string{"esc", "close"}
		if m.popup == noPopup {
			if m.session.canUpdate() {
				if len(parseFilter(v.state.filter)) > 0 {
					keys = append(keys, "e", "edit shown", "E", "edit all")
				} else {
					keys = append(keys, "e", "edit")
				}
			}
			last = []string{"esc", "back", "?", "help"}
		}
	case m.popup == helpPopup:
		keys, last = []string{"↑↓", "scroll", "esc", "close"}, nil
	case m.popup == draftPopup:
		keys, last = []string{"e", "edit again", "esc", "discard"}, nil
	case m.popup == operationPopup:
		keys, last = []string{"enter", "choose", "esc", "close"}, nil
	case m.popup == shellPopup:
		keys, last = []string{"enter", "review", "↑↓", "earlier commands", "esc", "close"}, nil
	case m.popup == resultPopup:
		keys, last = []string{"s", "next command", "↑↓", "scroll", "c", "show commands", "esc", "close"}, nil
		if m.showCommands {
			keys[5] = "hide commands"
		}
	case m.focus == onPage:
		keys = []string{"tab", "next section", "↑↓", "move"}
		if m.open.section == alarmsSection || m.open.section == operationsSection {
			keys = append(keys, "enter", "details")
		}
		if m.session.canUpdate() {
			if m.open.key.list == devicesList {
				keys = append(keys, "s", "shell", "o", "operation")
			}
			keys = append(keys, "e", "edit JSON")
		}
		if len(m.jobs) > 0 {
			if m.canUndo() {
				keys = append(keys, "u", "undo")
			}
			keys = append(keys, "c", "changes")
		}
		last = []string{"esc", "back", "?", "help"}
	case m.focus == onPanel:
		keys, last = []string{"space", "add or remove", "enter", "review", "type", "filter", "esc", "back"}, nil
		if !m.session.canUpdate() {
			keys = []string{"type", "filter", "esc", "back"}
		}
	case m.focus == onSearch:
		keys, last = []string{"enter", "keep", "esc", "clear", "↑↓", "move"}, nil
	default:
		keys = []string{"/", "search", "space", "select", "a", "all"}
		change := m.session.canUpdate()
		switch p.list {
		case devicesList:
			keys = append(keys, "enter", "open")
			if change {
				keys = append(keys, "s", "shell", "o", "operation", "e", "edit JSON")
			}
			keys = append(keys, "f", "by group")
		case deviceGroupsList:
			keys = []string{"/", "search", "enter", "devices", "v", "JSON"}
			if change {
				keys = append(keys, "e", "edit JSON")
			}
		default:
			keys = append(keys, "g", p.groupNoun()+"s")
			if change && p.list != tenantsList {
				keys = append(keys, "e", "enable", "d", "disable")
			}
			keys = append(keys, "f", "by "+p.groupNoun(), "v", "JSON")
		}
		if len(m.jobs) > 0 {
			if m.canUndo() {
				keys = append(keys, "u", "undo")
			}
			keys = append(keys, "c", "changes")
		}
		last = []string{"?", "help", "q", "quit"}
	}
	gap := "   "
	if m.width < 100 {
		gap = "  "
	}
	width := func(pairs []string) int {
		n := 0
		for i := 0; i < len(pairs); i += 2 {
			n += ansi.StringWidth(pairs[i]) + ansi.StringWidth(pairs[i+1]) + 1 + len(gap)
		}
		return n
	}
	// a small terminal shows the most important keys, "?" has them all
	for _, key := range []string{"p", "E", "v", "f", "a", "c", "↑↓", "space", "u", "o", "e", "d", "tab", "y", "z", "+", "/", "type"} {
		if i := slices.Index(keys, key); i >= 0 && width(keys)+width(last) > m.width {
			keys = slices.Delete(keys, i, i+2)
		}
	}
	line := " "
	all := slices.Concat(keys, last)
	for i := 0; i < len(all); i += 2 {
		text := fg(t.accent).Bold(true).Render(all[i]) + " " + fg(t.subtle).Render(all[i+1])
		if key := all[i]; key != "type" && key != "↑↓" {
			m.zone(ansi.StringWidth(line), y, ansi.StringWidth(text), 1, m.press(key))
		}
		line += text + gap
	}
	return strings.TrimRight(line, " ")
}
