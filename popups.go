package main

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func (m *model) popupWidth() int {
	wide := max(12, min(m.width-4, 68))
	if m.showCommands && m.popup != pickPopup && m.popup != helpPopup && m.popup != itemPopup {
		wide = max(12, min(m.width-4, 116))
	}
	if m.popup == resultPopup || m.popup == itemPopup || (m.popup == confirmPopup && len(m.proposed.commands[0].Preview) > 0) {
		wide = max(wide, min(m.width-4, 100))
	}
	return wide
}

// drawPopup draws the open popup in the middle of the lines
func (m *model) drawPopup(lines []string) []string {
	t, wide := m.theme, m.popupWidth()
	var v *tree
	f := frame{color: t.accent}
	var body, foot []string
	cursor := -1 // the line which must be visible, otherwise m.scroll is used
	var click func(line int) tea.Cmd
	switch m.popup {
	case pickPopup:
		wide = min(wide, 50)
		p := m.page()
		f.title = bold.Render(fmt.Sprintf("Show %ss with one %s", p.rowNoun(), p.groupNoun()))
		if p.list != tenantsList {
			f.title = bold.Render("Show users in one group")
		}
		groups := m.pick.match(p.groups)
		for i, g := range groups {
			body = append(body, m.pickLine(g, i == m.pick.cursor, wide-2))
		}
		if len(groups) == 0 {
			body = []string{"  " + fg(t.subtle).Render(fmt.Sprintf("No %s matches", p.groupNoun()))}
		}
		cursor = m.pick.cursor
		click = func(i int) tea.Cmd { m.pick.cursor = i; return m.pickKey("enter", "") }
	case confirmPopup:
		f.title = bold.Render(m.question())
		body = m.confirmLines(wide - 2)
		foot = []string{"", ""} // the buttons are drawn when the position is known
	case changesPopup:
		f.title = bold.Render("Changes")
		body = m.changesLines(wide - 2)
	case helpPopup:
		f.title = bold.Render("Keys")
		body = m.helpLines()
	case draftPopup:
		f.title = bold.Render("This text can't be used")
		body = m.draftLines(wide - 2)
	case operationPopup:
		f.title = bold.Render("Send an operation to " + m.targetName(m.opTargets))
		body = m.operationLines(wide - 2)
		click = func(i int) tea.Cmd {
			if i >= len(operationKinds) {
				return nil
			}
			m.opCursor = i
			return m.operationKey("enter")
		}
	case shellPopup:
		f.title = bold.Render("Shell command on " + m.targetName(m.opTargets))
		body = m.shellLines(wide - 2)
	case resultPopup:
		f.title = bold.Render(m.result.commands[0].Label)
		body = m.sentLines(m.result, wide-2)
		if m.showCommands {
			body = append(m.commandLines(m.result.commands[0], wide-2), append([]string{""}, body...)...)
		}
	case itemPopup:
		f.title = bold.Render(m.item.Title)
		v = m.openTree()
		body = make([]string, max(1, len(v.lines))) // drawn when the position is known
	}

	head := []string{""}
	if m.popup == pickPopup {
		filter := "  " + fg(t.accent).Bold(true).Render("/") + " " + m.pick.filter + fg(t.accent).Render("▏")
		if m.pick.filter == "" {
			filter += fg(t.subtle).Render("type to filter")
		}
		head = []string{filter, ""}
	}
	if m.popup == shellPopup {
		head = []string{"", m.shellInput(wide - 2), ""}
	}
	if v != nil {
		head = []string{"", ""}
	}
	if len(foot) == 0 {
		foot = []string{""}
	}
	// the popup keeps its size while its list is filtered
	content := len(body)
	if m.popup == pickPopup {
		content = max(1, len(m.page().groups))
	}
	if v != nil {
		content = max(content, v.most)
	}
	space := max(1, min(content, len(lines)-2-len(head)-len(foot)))
	m.scrollable = max(0, len(body)-space)
	from := min(m.scroll, m.scrollable)
	if cursor >= 0 {
		from = max(0, min(cursor-space/2, m.scrollable))
	}
	if v != nil {
		from = v.show(space)
	}
	visible := body[from:min(len(body), from+space)]
	if len(body) > space {
		f.right = fg(t.subtle).Render(fmt.Sprintf("%d-%d of %d", from+1, from+len(visible), len(body)))
	}
	height := len(head) + space + len(foot) + 2
	x, y := max(0, (m.width-wide)/2), max(0, (len(lines)-height)/2)
	if m.popup == confirmPopup {
		foot[0], foot[1] = "", m.confirmButtons(x+1, y+height-2, wide-2)
	}
	if v != nil {
		head[0] = m.filterLine(v, x+1, y+1, wide-2)
		visible = m.treeLines(v, x+1, y+1+len(head), wide-2, space)
	}
	if click != nil {
		for i := range visible {
			m.zone(x, y+1+len(head)+i, wide, 1, func() tea.Cmd { return click(from + i) })
		}
	}
	all := append(head, visible...)
	for len(all) < len(head)+space {
		all = append(all, "")
	}
	return overlay(lines, f.draw(append(all, foot...), wide, height), x, y, m.width, fg(t.border))
}

func (m *model) pickLine(g Group, cursor bool, width int) string {
	base, bar := lipgloss.NewStyle(), " "
	if cursor {
		base, bar = base.Background(m.theme.row).Bold(true), symBar
	}
	return base.Foreground(m.theme.accent).Render(bar) + base.Render(pad(" "+g.Label(), width-1))
}

// question is the title of the confirmation
func (m *model) question() string {
	j := m.proposed
	if j.commands[0].Kind == sendOperation {
		return m.operationQuestion(j.commands[0])
	}
	text := fmt.Sprintf("Make these %d changes?", len(j.commands))
	if len(j.commands) == 1 {
		text = j.commands[0].Sentence() + "?"
	}
	if j.undoes != nil {
		text = "Undo: " + strings.ToLower(text[:1]) + text[1:]
	}
	if m.session.Dry {
		text += " (dry run)"
	}
	return text
}

func (m *model) operationQuestion(cmd Command) string {
	text := fmt.Sprintf("Send %q to %s?", cmd.Label, m.targetName(cmd.Rows))
	if strings.HasPrefix(cmd.Label, "$ ") {
		text = fmt.Sprintf("Run this shell command on %s?", m.targetName(cmd.Rows))
	}
	if m.session.Dry {
		text += " (dry run)"
	}
	return text
}

// confirmDetails is the dialog for a change of JSON or an operation
func (m *model) confirmDetails(cmd Command, width int) []string {
	var lines []string
	if len(cmd.Preview) > 0 {
		lines = m.previewLines(cmd.Preview, width)
	} else {
		for _, line := range cut(cmd.Label, max(6, width-6)) {
			lines = append(lines, "    "+bold.Render(line))
		}
	}
	if cmd.Kind == sendOperation {
		if len(cmd.Rows) > 1 {
			lines = append(lines, "")
			for _, line := range wrap(titles(cmd.Rows), max(6, width-6)) {
				lines = append(lines, "    "+line)
			}
		}
		lines = append(lines, m.warnings(m.operationWarnings(cmd.Rows, operationFragment(object(cmd.Body))), width)...)
	}
	if n := len(m.proposed.conflicts); n > 0 {
		names := strings.Join(m.proposed.conflicts, ", ")
		lines = append(lines, m.warnings([]string{"Changed by somebody else in the meantime: " + names + ". This overwrites it."}, width)...)
	}
	if m.showCommands {
		lines = append(append(lines, ""), m.commandLines(cmd, width)...)
	}
	return lines
}

func (m *model) confirmLines(width int) []string {
	t, j := m.theme, m.proposed
	var lines []string
	if kind := j.commands[0].Kind; kind == editDoc || kind == sendOperation {
		return append(m.confirmDetails(j.commands[0], width), m.warnings(slices.DeleteFunc(
			[]string{m.ownUserWarning(j.commands)}, func(s string) bool { return s == "" }), width)...)
	}
	for i, cmd := range j.commands {
		if i > 0 {
			lines = append(lines, "")
		}
		if len(j.commands) > 1 {
			lines = append(lines, "  "+m.changeIcon(cmd)+" "+bold.Render(cmd.Sentence()))
		}
		for _, line := range wrap(titles(cmd.Rows), max(6, width-6)) {
			lines = append(lines, "    "+line)
		}
		if m.showCommands {
			lines = append(lines, m.commandLines(cmd, width)...)
		}
	}
	if text := m.ownUserWarning(j.commands); text != "" {
		lines = append(lines, "")
		for _, line := range wrap(text, max(6, width-6)) {
			lines = append(lines, "  "+fg(t.accent).Bold(true).Render(symWarn+" "+line))
		}
	}
	return lines
}

func (m *model) changeIcon(cmd Command) string {
	if cmd.Kind == disableUser || cmd.removes() {
		return fg(m.theme.bad).Bold(true).Render(symRemove)
	}
	return fg(m.theme.good).Bold(true).Render(symAdd)
}

func (m *model) commandLines(cmd Command, width int) []string {
	var lines []string
	for _, line := range wrap(cmd.String(), max(6, width-6)) {
		lines = append(lines, "    "+fg(m.theme.info).Render(line))
	}
	return lines
}

func (m *model) confirmButtons(x, y, width int) string {
	t := m.theme
	cancel, apply := m.button("Cancel esc", false), m.button("Apply y", true)
	if !m.yes {
		// the button with the focus is filled. Apply keeps its color, as it is the main one
		cancel = lipgloss.NewStyle().Background(t.subtle).Foreground(t.onFocus).Bold(true).Render("  Cancel esc  ")
		apply = lipgloss.NewStyle().Background(t.chip).Foreground(t.accent).Bold(true).Render("  Apply y  ")
	}
	line := strings.Repeat(" ", max(1, width-ansi.StringWidth(cancel)-ansi.StringWidth(apply)-3)) + cancel + " " + apply
	end := ansi.StringWidth(line)
	m.zone(x+end-ansi.StringWidth(apply), y, ansi.StringWidth(apply), 1, m.press("y"))
	m.zone(x+end-ansi.StringWidth(apply)-1-ansi.StringWidth(cancel), y, ansi.StringWidth(cancel), 1, m.press("esc"))
	return line
}

// changesLines lists the changes of this session, the last one first
func (m *model) changesLines(width int) []string {
	t := m.theme
	if len(m.jobs) == 0 {
		return []string{"  " + fg(t.subtle).Render("Nothing was changed yet")}
	}
	var lines []string
	add := func(indent string, style lipgloss.Style, text string) {
		for _, line := range wrap(text, max(6, width-len(indent)-2)) {
			lines = append(lines, indent+style.Render(line))
		}
	}
	for i := len(m.jobs) - 1; i >= 0; i-- {
		j := m.jobs[i]
		for n, cmd := range j.commands {
			icon, note := "", ""
			failed := j.notDone(cmd)
			switch {
			case j.state == jobWaiting:
				icon, note = fg(t.subtle).Render("·"), "waiting"
			case j.state == jobRunning && n == len(j.errs), j.state == jobChecking:
				icon = m.spinner()
			case n >= len(j.errs) && j.finished():
				icon, note = fg(t.bad).Bold(true).Render(symNo), "not started"
			case n >= len(j.errs):
				icon, note = fg(t.subtle).Render("·"), "next"
			case j.unfinished() > 0 && j.finished() && !m.now().After(j.followUntil):
				icon, note = m.spinner(), "waiting for the result"
			case slices.ContainsFunc(j.sent, func(s sent) bool { return s.item.Status == "FAILED" }), len(failed) > 0 || j.errs[n] != nil || len(j.problems) > 0:
				icon = fg(t.bad).Bold(true).Render(symNo)
			default:
				icon = fg(t.good).Render(symYes)
			}
			if j.undone && note == "" {
				note = "undone"
			}
			if j.undoes != nil && note == "" {
				note = "undo"
			}
			line := "  " + icon + " " + cmd.Sentence()
			if note != "" {
				line += "  " + fg(t.subtle).Render(note)
			}
			lines = append(lines, line)
			if len(failed) > 0 && n < len(j.errs) {
				what := "Not changed: "
				if cmd.Kind == sendOperation {
					what = "Not sent: "
				}
				add("    ", lipgloss.NewStyle(), what+titles(failed))
			}
			if n < len(j.errs) && j.errs[n] != nil {
				for text := range strings.SplitSeq(j.errs[n].Error(), "\n") {
					add("    ", fg(t.bad), text)
				}
			}
			if m.showCommands {
				lines = append(lines, m.commandLines(cmd, width)...)
			}
		}
		if len(j.sent) > 0 {
			for _, line := range m.sentLines(j, width-2) {
				lines = append(lines, "  "+line)
			}
		}
		for _, text := range j.problems {
			add("    ", fg(t.bad), text)
		}
	}
	return lines
}

func (m *model) helpLines() []string {
	t := m.theme
	var lines []string
	for _, line := range [][2]string{
		{"", "Lists"},
		{"1 to 5", "users, device users, devices, groups, tenants"},
		{"/", "search"},
		{"f", "only one group or application"},
		{"v", "JSON of the row"},
		{"space  a", "select a row, all shown rows"},
		{"esc", "clear the search, the group, the selection"},
		{"r", "reload"},
		{"", "Changes"},
		{"g  enter", "edit groups or applications"},
		{"e  d", "enable, disable users"},
		{"e", "edit the JSON in your editor (not in user lists)"},
		{"u", "undo the last change"},
		{"c", "changes, errors and commands"},
		{"", "Devices"},
		{"enter", "page of the device, devices of the group"},
		{"s", "send a shell command"},
		{"o", "send a restart or your own operation"},
		{"", "JSON"},
		{"/", "filter: name  -hide  =value  .exact.path  c8y_*"},
		{"-  +", "hide the property, show only this one"},
		{"backspace", "remove the last word of the filter"},
		{"enter  ← →", "fold, unfold"},
		{"z", "fold or unfold all"},
		{"e  E", "edit what the filter shows, or everything"},
		{"y  p", "copy the value, copy the path for --select"},
		{"", "Symbols"},
		{symOn + "  " + symOff, "enabled or available, or not"},
		{symYes + "  " + symSome, "all or some of the selected rows have it"},
		{symAdd + "  " + symRemove, "will be added, removed"},
	} {
		if line[0] == "" {
			if len(lines) > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, "  "+bold.Render(line[1]))
			continue
		}
		lines = append(lines, "  "+fg(t.accent).Render(pad(line[0], 10))+" "+line[1])
	}
	return append(lines, "", "  "+fg(t.subtle).Render("Without a selection, the row at the cursor is used."),
		"  "+fg(t.subtle).Render("The mouse works too."))
}

func titles(rows []Row) string {
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row.Title)
	}
	return strings.Join(names, ", ")
}
