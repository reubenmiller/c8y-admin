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

// header (2), message (1) and keys (1) are around the body
const frameLines = 4

func (m *model) bodyHeight() int { return max(1, m.height-frameLines) }

// rows is the number of users on the screen: the body without the line of column names
func (m *model) rows() int { return max(1, m.bodyHeight()-1) }

func (m *model) View() tea.View {
	var body []string
	switch m.screen {
	case groupScreen:
		body = m.groupLines()
	case confirmScreen, runScreen, resultScreen:
		text := m.textLines()
		body = text[min(m.scroll, len(text)):]
	default:
		body = m.listLines()
	}
	for len(body) < m.bodyHeight() {
		body = append(body, "")
	}
	lines := append([]string{m.headerLine(), m.statusLine()}, body[:m.bodyHeight()]...)
	lines = append(lines, m.messageLine(), m.keyLine())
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
		mode = warnStyle.Render(mode + " (no removing from groups)")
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
	case groupScreen:
		line := "Groups for " + names(m.targets)
		if m.groupFilter != "" {
			line += "   filter: " + m.groupFilter
		}
		return line
	case confirmScreen:
		return titleStyle.Render(fmt.Sprintf("Run %s?", plural(len(m.commands), "command")))
	case runScreen:
		if m.checking {
			return "Checking the result..."
		}
		return fmt.Sprintf("Running command %d of %d...", min(m.step+1, len(m.commands)), len(m.commands))
	case resultScreen:
		return errorStyle.Render("Not everything was changed")
	}

	kind := "Users"
	if m.devices {
		kind = "Device users"
	}
	line := fmt.Sprintf("%s  %d of %d", kind, len(m.shown), len(m.users))
	if m.loading {
		line = kind + "  loading..."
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
		return fmt.Sprintf("loading the groups of %s... esc cancels", plural(len(m.targets), "user"))
	case m.isError:
		return errorStyle.Render(m.message)
	}
	return okStyle.Render(m.message)
}

func (m *model) keyLine() string {
	pairs := []string{"space", "mark", "a", "all shown", "g", "groups", "e", "enable", "d", "disable",
		"/", "filter", "u", "device users", "r", "reload", "q", "quit"}
	if m.devices {
		pairs[13] = "users"
	}
	switch m.screen {
	case groupScreen:
		pairs = []string{"space", "add or remove", "enter", "show commands", "type", "filter", "esc", "back"}
	case confirmScreen:
		pairs = []string{"y", "run", "esc", "back"}
		if len(m.textLines()) > m.bodyHeight() {
			pairs = append(pairs, "up/down", "scroll")
		}
	case runScreen:
		pairs = []string{"esc", "stop after this command"}
	case resultScreen:
		pairs = []string{"esc", "back to the list"}
	default:
		if m.typing {
			pairs = []string{"type", "name, email, disabled", "enter", "keep filter", "esc", "clear"}
		}
	}
	var line []string
	for i := 0; i < len(pairs); i += 2 {
		line = append(line, keyStyle.Render(pairs[i])+" "+pairs[i+1])
	}
	return strings.Join(line, "  ")
}

func (m *model) listLines() []string {
	nameWidth, userWidth := 0, 0
	for _, u := range m.users {
		userWidth = max(userWidth, ansi.StringWidth(u.UserName))
		nameWidth = max(nameWidth, ansi.StringWidth(u.Name))
	}
	userWidth = max(8, min(userWidth, m.width/3))
	nameWidth = max(4, min(nameWidth, m.width/4))
	row := func(mark, user, name, state, groups string) string {
		return mark + " " + pad(user, userWidth) + "  " + pad(name, nameWidth) + "  " + pad(state, 8) + "  " + groups
	}
	lines := []string{faintStyle.Render(row("    ", "USERNAME", "NAME", "STATE", "GROUPS"))}
	if len(m.shown) == 0 && !m.loading {
		return append(lines, "    no users")
	}
	for i := m.offset; i < min(len(m.shown), m.offset+m.rows()); i++ {
		u := m.shown[i]
		mark := " [ ]"
		if m.marked[u.ID] {
			mark = " [x]"
		}
		if i == m.cursor {
			mark = ">" + mark[1:]
		}
		line := ansi.Truncate(row(mark, u.UserName, u.Name, stateName(u.Enabled), m.groupNames(u.ID)), m.width, "~")
		switch {
		case i == m.cursor:
			line = cursorStyle.Render(pad(line, m.width))
		case !u.Enabled:
			line = disabledStyle.Render(line)
		}
		lines = append(lines, line)
	}
	return lines
}

// groupNames returns the groups of a user as text, "..." while they are loaded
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
			found = append(found, clean(g.Name))
		}
	}
	return strings.Join(found, ", ")
}

func (m *model) groupLines() []string {
	groups := m.shownGroups()
	if len(groups) == 0 {
		return []string{"    no group matches"}
	}
	width := 0
	for _, g := range groups {
		width = max(width, ansi.StringWidth(clean(g.Name)))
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
		line := fmt.Sprintf("%s%s %s  %s", pointer, mark, pad(clean(g.Name), min(width, m.width/2)), note)
		switch {
		case i == m.groupCursor:
			line = cursorStyle.Render(pad(line, m.width))
		case changed:
			line = warnStyle.Render(line)
		}
		lines = append(lines, line)
	}
	from := max(0, min(m.groupCursor-m.bodyHeight()+1, len(lines)-1))
	return lines[from:]
}

// textLines is the text of the confirm, run and result screens, wrapped to the width
func (m *model) textLines() []string {
	var lines []string
	add := func(style lipgloss.Style, indent, text string) {
		for line := range strings.SplitSeq(ansi.Wrap(text, max(10, m.width-len(indent)-1), ","), "\n") {
			lines = append(lines, style.Render(indent+line))
		}
	}
	plain := lipgloss.NewStyle()
	switch m.screen {
	case confirmScreen, runScreen:
		for i, cmd := range m.commands {
			mark := "  "
			if m.screen == runScreen {
				switch {
				case i < len(m.errs) && m.errs[i] != nil:
					mark = "! "
				case i < len(m.errs):
					mark = "+ "
				case i == m.step:
					mark = "> "
				}
			}
			add(titleStyle, mark, fmt.Sprintf("%s: %s", cmd.Describe(), plural(len(cmd.Users), "user")))
			add(plain, "    ", cmd.String())
			lines = append(lines, "")
		}
		if text := m.ownUserWarning(); text != "" {
			add(warnStyle, "  ", text)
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
			add(plain, "  ", "The users which are not done are still marked.")
		}
	}
	return lines
}

// ownUserWarning is shown if the user of the session could lose access
func (m *model) ownUserWarning() string {
	for _, cmd := range m.commands {
		if cmd.Kind != disableUser && cmd.Kind != removeFromGroup {
			continue
		}
		for _, u := range cmd.Users {
			if m.session.User != "" && (strings.EqualFold(u.ID, m.session.User) || strings.EqualFold(u.UserName, m.session.User)) {
				return fmt.Sprintf("Careful: %s is the user of this session. You could lose access.", u.UserName)
			}
		}
	}
	return ""
}

func names(users []User) string {
	var list []string
	for _, u := range users {
		list = append(list, u.UserName)
	}
	if len(list) > 3 {
		list = append(list[:3], fmt.Sprintf("and %d more", len(users)-3))
	}
	return strings.Join(list, ", ")
}

// pad makes the text exactly width cells wide
func pad(s string, width int) string {
	s = ansi.Truncate(s, width, "~")
	return s + strings.Repeat(" ", max(0, width-ansi.StringWidth(s)))
}

func shorten(s string, width int) string { return ansi.Truncate(s, width, "...") }
