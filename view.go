package main

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Only the 16 colors of the terminal, so the screen follows its theme. Nothing is shown by
// color alone
var (
	titleStyle    = lipgloss.NewStyle().Bold(true)
	faintStyle    = lipgloss.NewStyle().Faint(true)
	cursorStyle   = lipgloss.NewStyle().Reverse(true)
	keyStyle      = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Yellow)
	errorStyle    = lipgloss.NewStyle().Foreground(lipgloss.Red)
	okStyle       = lipgloss.NewStyle().Foreground(lipgloss.Green)
	warnStyle     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Yellow)
	disabledStyle = lipgloss.NewStyle().Foreground(lipgloss.Red)
)

// header (2), message (1) and keys (2) are around the body
const frameLines = 5

func (m *model) bodyHeight() int { return max(1, m.height-frameLines) }

// pageRows is the number of rows on the screen: the body without the line of column names
func (m *model) pageRows() int { return max(1, m.bodyHeight()-1) }

func (m *model) View() tea.View {
	var body []string
	switch m.screen {
	case groupScreen:
		body = m.groupLines()
	case pickScreen:
		body = m.pickLines()
	case confirmScreen, runScreen:
		body = m.dialogLines()
	case resultScreen, historyScreen:
		text := m.textLines()
		body = text[min(m.scroll, len(text)):]
	default:
		body = m.listLines()
	}
	for len(body) < m.bodyHeight() {
		body = append(body, "")
	}
	lines := append([]string{m.headerLine(), m.statusLine()}, body[:m.bodyHeight()]...)
	lines = append(append(lines, m.messageLine()), m.keyLines()...)
	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], m.width, "")
	}
	v := tea.NewView(strings.Join(lines, "\n"))
	v.AltScreen = true
	v.WindowTitle = "c8y admin"
	return v
}

func (m *model) headerLine() string {
	mode := "mode: " + m.modeName()
	switch {
	case !m.session.canUpdate():
		mode = okStyle.Render(mode + " (read-only)")
	case !m.session.canDelete():
		mode = warnStyle.Render(mode + " (no removing)")
	default:
		mode = warnStyle.Render(mode)
	}
	if m.session.Dry {
		mode += "  " + warnStyle.Render("DRY RUN")
	}
	host := strings.TrimPrefix(m.session.Host, "https://")
	return titleStyle.Render(clean(m.session.Tenant+"  "+host)) + "  " + clean(m.session.User) + "  " + mode
}

func (m *model) statusLine() string {
	switch m.screen {
	case groupScreen, pickScreen:
		line := "Groups for " + names(m.targets)
		if m.screen == pickScreen {
			line = fmt.Sprintf("Show only the %ss in one %s", m.rowNoun(), m.groupNoun())
		} else if m.list == tenantsList {
			line = "Applications for " + names(m.targets)
		}
		if m.groupFilter != "" {
			line += "   filter: " + m.groupFilter
		}
		return line
	case resultScreen:
		return errorStyle.Render("Not everything was changed")
	case historyScreen:
		return "Commands which were run"
	}

	kind := map[list]string{usersList: "Users", devicesList: "Device users", tenantsList: "Tenants"}[m.list]
	line := fmt.Sprintf("%s  %d of %d", kind, len(m.shown), len(m.all))
	if m.loading {
		line = kind + "  loading..."
	}
	if m.only != nil {
		line += "   in: " + m.only.Label()
		if m.onlyIDs == nil {
			line += " (loading...)"
		}
	}
	if n := len(m.marked); n > 0 {
		hidden := n
		for _, u := range m.shown {
			if m.marked[u.ID] {
				hidden--
			}
		}
		line += "   " + keyStyle.Render(fmt.Sprintf("%d marked", n))
		if hidden > 0 {
			line += keyStyle.Render(fmt.Sprintf(" (%d hidden by the filter)", hidden))
		}
	}
	if m.typing {
		line += "   filter: " + m.filter + cursorStyle.Render(" ")
	} else if m.filter != "" {
		line += "   filter: " + m.filter
	}
	return line
}

func (m *model) messageLine() string {
	switch {
	case m.waiting:
		return fmt.Sprintf("loading the %ss of %s... esc cancels", m.groupNoun(), plural(len(m.targets), m.rowNoun()))
	case m.isError:
		return errorStyle.Render(m.message)
	}
	return okStyle.Render(m.message)
}

func (m *model) keyLines() []string {
	pairs := []string{"space", "mark", "a", "mark all shown", "g", "groups", "e", "enable", "d", "disable", "c", "commands"}
	other := []string{"/", "filter", "f", "by group", "1", "users", "2", "devices", "3", "tenants", "r", "reload", "q", "quit"}
	if m.list == tenantsList {
		pairs = []string{"space", "mark", "a", "mark all shown", "g", "applications", "c", "commands"}
		other[3] = "by application"
	}
	if m.screen != listScreen || m.typing {
		other = nil
	}
	switch m.screen {
	case pickScreen:
		pairs = []string{"enter", "choose", "type", "filter", "esc", "back"}
	case groupScreen:
		pairs = []string{"space", "add or remove", "enter", "continue", "type", "filter", "esc", "back"}
	case confirmScreen:
		pairs = []string{"y", "yes", "esc", "no", "c", "show commands"}
		if m.showCommands {
			pairs[5] = "hide commands"
		}
		if len(m.textLines()) > m.textHeight() {
			pairs = append(pairs, "up/down", "scroll")
		}
	case runScreen:
		pairs = []string{"esc", "stop after this change"}
	case resultScreen, historyScreen:
		pairs = []string{"esc", "back to the list"}
	default:
		if m.typing {
			pairs = []string{"type", "name, email or state", "enter", "keep filter", "esc", "clear"}
		}
	}
	return []string{keyLine(pairs), keyLine(other)}
}

func keyLine(pairs []string) string {
	var line []string
	for i := 0; i < len(pairs); i += 2 {
		line = append(line, keyStyle.Render(pairs[i])+" "+pairs[i+1])
	}
	return strings.Join(line, "  ")
}

func (m *model) listLines() []string {
	nameWidth, userWidth := 0, 0
	for _, u := range m.all {
		userWidth = max(userWidth, ansi.StringWidth(u.Title))
		nameWidth = max(nameWidth, ansi.StringWidth(u.Name))
	}
	userWidth = max(8, min(userWidth, m.width/3))
	nameWidth = max(4, min(nameWidth, m.width/4))
	row := func(mark, user, name, state, groups string) string {
		return mark + " " + pad(user, userWidth) + "  " + pad(name, nameWidth) + "  " + pad(state, 8) + "  " + groups
	}
	header := row("    ", "USERNAME", "NAME", "STATE", "GROUPS")
	if m.list == tenantsList {
		header = row("    ", "TENANT", "COMPANY", "STATE", "APPLICATIONS")
	}
	lines := []string{faintStyle.Render(header)}
	if len(m.shown) == 0 && !m.loading && (m.only == nil || m.onlyIDs != nil) {
		return append(lines, fmt.Sprintf("    no %ss", m.rowNoun()))
	}
	for i := m.offset; i < min(len(m.shown), m.offset+m.pageRows()); i++ {
		u := m.shown[i]
		mark := " [ ]"
		if m.marked[u.ID] {
			mark = " [x]"
		}
		if i == m.cursor {
			mark = ">" + mark[1:]
		}
		line := ansi.Truncate(row(mark, u.Title, u.Name, m.stateName(u.On), m.groupNames(u.ID)), m.width, "~")
		switch {
		case i == m.cursor:
			line = cursorStyle.Render(pad(line, m.width))
		case !u.On:
			line = disabledStyle.Render(line)
		}
		lines = append(lines, line)
	}
	return lines
}

// groupNames returns the groups of a row as text, "..." while they are loaded
func (m *model) groupNames(user string) string {
	ids, ok := m.member[user]
	switch {
	case ok:
	case m.memberErr[user] != nil:
		return "? (not loaded)"
	default:
		return "..."
	}
	var found []string
	for _, g := range m.groups {
		if slices.Contains(ids, g.ID) {
			found = append(found, g.Label())
		}
	}
	// e.g. an application of another tenant, which is not in the own list
	if n := len(ids) - len(found); n > 0 && len(m.groups) > 0 {
		found = append(found, fmt.Sprintf("+%d other", n))
	}
	return strings.Join(found, ", ")
}

func (m *model) groupLines() []string {
	groups := m.shownGroups()
	if len(groups) == 0 {
		return []string{fmt.Sprintf("    no %s matches", m.groupNoun())}
	}
	width := 0
	for _, g := range groups {
		width = max(width, ansi.StringWidth(g.Label()))
	}
	var lines []string
	for i, g := range groups {
		in := m.membersIn(g.ID)
		mark, note := "[ ]", ""
		switch {
		case in == len(m.targets):
			mark = "[x]"
		case in > 0:
			mark = "[-]"
		}
		if in > 0 && len(m.targets) > 1 {
			note = fmt.Sprintf("%d of %d", in, len(m.targets))
		}
		if want, changed := m.want[g.ID]; changed && want {
			mark, note = "[x]", fmt.Sprintf("add %d", len(m.targets)-in)
		} else if changed {
			mark, note = "[ ]", fmt.Sprintf("remove %d", in)
		}
		_, changed := m.want[g.ID]
		pointer := " "
		if i == m.groupCursor {
			pointer = ">"
		}
		line := fmt.Sprintf("%s%s %s  %s", pointer, mark, pad(g.Label(), min(width, m.width/2)), note)
		switch {
		case i == m.groupCursor:
			line = cursorStyle.Render(pad(line, m.width))
		case changed:
			line = warnStyle.Render(line)
		}
		lines = append(lines, line)
	}
	return m.aroundGroupCursor(lines)
}

func (m *model) pickLines() []string {
	var lines []string
	for i, g := range m.shownGroups() {
		if i == m.groupCursor {
			lines = append(lines, cursorStyle.Render(pad("> "+g.Label(), m.width)))
		} else {
			lines = append(lines, "  "+g.Label())
		}
	}
	if len(lines) == 0 {
		return []string{fmt.Sprintf("    no %s matches", m.groupNoun())}
	}
	return m.aroundGroupCursor(lines)
}

func (m *model) aroundGroupCursor(lines []string) []string {
	return lines[max(0, min(m.groupCursor-m.bodyHeight()+1, len(lines)-1)):]
}

// dialogLines draws the confirm and run dialog over the list
func (m *model) dialogLines() []string {
	title := "Make this change?"
	if len(m.commands) > 1 {
		title = fmt.Sprintf("Make these %d changes?", len(m.commands))
	}
	if m.screen == runScreen {
		title = fmt.Sprintf("Working... %d of %d", min(m.step+1, len(m.commands)), len(m.commands))
		if m.checking {
			title = "Checking the result..."
		}
	}
	text := m.textLines()
	text = text[min(m.scroll, len(text)):]
	text = text[:min(len(text), m.textHeight())]
	width := m.textWidth()
	box := []string{"+" + strings.Repeat("-", width+2) + "+"}
	for _, line := range append([]string{titleStyle.Render(title), ""}, text...) {
		box = append(box, "| "+pad(line, width)+" |")
	}
	box = append(box, box[0])

	lines := m.listLines()
	for len(lines) < m.bodyHeight() {
		lines = append(lines, "")
	}
	left := max(0, (m.width-width-4)/2)
	top := max(0, (m.bodyHeight()-len(box))/2)
	for i := range lines {
		plain := ansi.Strip(lines[i])
		if i < top || i >= top+len(box) {
			lines[i] = faintStyle.Render(plain)
			continue
		}
		plain = pad(plain, m.width)
		lines[i] = faintStyle.Render(ansi.Truncate(plain, left, "")) + box[i-top] +
			faintStyle.Render(ansi.TruncateLeft(plain, left+width+4, ""))
	}
	return lines
}

// textWidth and textHeight are the space for textLines
func (m *model) textWidth() int {
	if m.screen == confirmScreen || m.screen == runScreen {
		if m.showCommands {
			return max(10, m.width-8)
		}
		return max(10, min(m.width-8, 66))
	}
	return max(10, m.width-1)
}

func (m *model) textHeight() int {
	if m.screen == confirmScreen || m.screen == runScreen {
		return max(1, m.bodyHeight()-4) // border and title
	}
	return m.bodyHeight()
}

// textLines is the text of the dialog, result and history screens, wrapped to the width
func (m *model) textLines() []string {
	var lines []string
	add := func(style lipgloss.Style, indent, text string) {
		for _, line := range wrap(text, max(6, m.textWidth()-len(indent))) {
			lines = append(lines, style.Render(indent+line))
		}
	}
	plain := lipgloss.NewStyle()
	switch m.screen {
	case confirmScreen, runScreen:
		for i, cmd := range m.commands {
			mark := ""
			if m.screen == runScreen {
				mark = "  "
				switch {
				case i < len(m.errs) && m.errs[i] != nil:
					mark = "! "
				case i < len(m.errs):
					mark = "+ "
				case i == m.step:
					mark = "> "
				}
			}
			add(titleStyle, mark, cmd.Sentence())
			titles := make([]string, 0, len(cmd.Rows))
			for _, row := range cmd.Rows {
				titles = append(titles, row.Title)
			}
			add(plain, "  ", strings.Join(titles, ", "))
			if m.showCommands {
				add(faintStyle, "  ", cmd.String())
			}
			lines = append(lines, "")
		}
		if text := m.ownUserWarning(); text != "" {
			add(warnStyle, "", text)
			lines = append(lines, "")
		}
		lines = lines[:len(lines)-1]
	case historyScreen:
		for _, line := range m.history {
			add(plain, "", line)
		}
	case resultScreen:
		for _, f := range m.failures {
			add(errorStyle, "  ", f.title)
			for _, detail := range f.details {
				add(plain, "    ", detail)
			}
			lines = append(lines, "")
		}
		if len(m.marked) > 0 {
			add(plain, "  ", "What is not done is still marked.")
		}
	}
	return lines
}

// ownUserWarning is shown if the user of the session could lose access
func (m *model) ownUserWarning() string {
	for _, cmd := range m.commands {
		switch cmd.Kind {
		case enableUser, addToGroup, subscribeApp:
			continue
		case unsubscribeApp:
			for _, t := range cmd.Rows {
				if t.ID == m.session.Tenant {
					return fmt.Sprintf("Careful: %s is the tenant of this session.", t.Title)
				}
			}
			continue
		}
		for _, u := range cmd.Rows {
			if m.session.User != "" && (strings.EqualFold(u.ID, m.session.User) || strings.EqualFold(u.Title, m.session.User)) {
				return fmt.Sprintf("Careful: %s is the user of this session. You could lose access.", u.Title)
			}
		}
	}
	return ""
}

func names(rows []Row) string {
	var list []string
	for _, u := range rows {
		list = append(list, u.Title)
	}
	if len(list) > 3 {
		list = append(list[:3], fmt.Sprintf("and %d more", len(rows)-3))
	}
	return strings.Join(list, ", ")
}

// wrap breaks a text only after a space or a comma, so the flags of a command stay whole. A
// longer word is cut
func wrap(s string, width int) []string {
	var lines []string
	line := ""
	for word := range strings.SplitAfterSeq(strings.ReplaceAll(s, ",", ",\x00"), " ") {
		for part := range strings.SplitSeq(word, "\x00") {
			if ansi.StringWidth(line)+ansi.StringWidth(strings.TrimRight(part, " ")) > width {
				lines = append(lines, strings.TrimRight(line, " "))
				line = ""
			}
			for ansi.StringWidth(strings.TrimRight(part, " ")) > width {
				head := ansi.Truncate(part, width, "")
				lines = append(lines, head)
				part = part[len(head):]
			}
			line += part
		}
	}
	return append(lines, strings.TrimRight(line, " "))
}

// pad makes the text exactly width cells wide
func pad(s string, width int) string {
	s = ansi.Truncate(s, width, "~")
	return s + strings.Repeat(" ", max(0, width-ansi.StringWidth(s)))
}
