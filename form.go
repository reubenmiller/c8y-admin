package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type fieldKind int

const (
	textField fieldKind = iota
	choiceField
	rowsField // rows of another list
)

type option struct{ value, label string }

// formField is one line of a form
type formField struct {
	name, label string
	kind        fieldKind
	value       string
	hint        string
	needed      bool
	check       func(string) error
	options     []option

	// path is where the value is in the JSON of a row, and known are the values of the loaded rows
	path  string
	known []string

	from   list // only for rowsField
	many   bool
	picked []Row
	// query limits the rows, e.g. to the versions of the software in another field
	query func(f *form) (*Group, error)
	// of is the field which query reads. Without it, each change removes what was chosen
	of string
}

func (f *formField) empty() bool {
	if f.kind == rowsField {
		return len(f.picked) == 0
	}
	return strings.TrimSpace(f.value) == ""
}

// text is the value as the user sees it
func (f *formField) text() string {
	switch f.kind {
	case rowsField:
		return titles(f.picked)
	case choiceField:
		for _, o := range f.options {
			if o.value == f.value {
				return o.label
			}
		}
	}
	return strings.TrimSpace(f.value)
}

// form asks for some values. Enter goes on when everything which is needed is there
type form struct {
	title  string
	fields []formField
	at     int
	err    string
	note   string
	button string
	done   func(f *form) tea.Cmd
}

func (f *form) field(name string) *formField {
	i := slices.IndexFunc(f.fields, func(field formField) bool { return field.name == name })
	return &f.fields[i]
}

func (f *form) value(name string) string { return strings.TrimSpace(f.field(name).value) }

func (f *form) row(name string) Row {
	if picked := f.field(name).picked; len(picked) > 0 {
		return picked[0]
	}
	return Row{}
}

func (m *model) ask(f form) {
	m.form = &f
	m.popup, m.scroll = formPopup, 0
}

func (m *model) formKey(key, text string) tea.Cmd {
	f := m.form
	field := &f.fields[f.at]
	f.err = ""
	switch key {
	case "esc":
		m.popup, m.form = noPopup, nil
		return nil
	case "up", "shift+tab":
		f.at = (f.at + len(f.fields) - 1) % len(f.fields)
		return nil
	case "down", "tab":
		f.at = (f.at + 1) % len(f.fields)
		return nil
	case "enter":
		for i := range f.fields {
			field := &f.fields[i]
			problem := ""
			if field.needed && field.empty() {
				problem = field.label + " is missing"
			} else if field.check != nil && !field.empty() {
				if err := field.check(strings.TrimSpace(field.value)); err != nil {
					problem = field.label + ": " + err.Error()
				}
			}
			if problem == "" {
				continue
			}
			// the first enter only goes to what is missing
			if f.at != i && field.empty() {
				problem = ""
			}
			f.at, f.err = i, problem
			if field.kind == rowsField {
				return m.pickField(field, "")
			}
			return nil
		}
		m.popup = noPopup
		return f.done(f)
	}
	switch field.kind {
	case choiceField:
		by := map[string]int{"right": 1, "space": 1, "l": 1, "left": -1, "h": -1}[key]
		if by == 0 && text != "" {
			// a letter goes to the next choice which starts with it
			at := field.choice()
			for i := 1; i <= len(field.options); i++ {
				next := (at + i) % len(field.options)
				if strings.HasPrefix(strings.ToLower(field.options[next].label), strings.ToLower(text)) {
					by = i
					break
				}
			}
		}
		n := len(field.options)
		field.value = field.options[(field.choice()+by+n)%n].value
	case rowsField:
		switch {
		case key == "backspace" || key == "ctrl+u":
			field.picked = nil
			f.changed(field.name)
		case key == "space" || key == "right":
			return m.pickField(field, "")
		case text != "":
			return m.pickField(field, text)
		}
	default:
		if by := map[string]int{"right": 1, "left": -1}[key]; by != 0 && len(field.known) > 0 {
			// through the known values. Anything else can be typed
			all := append([]string{""}, field.known...)
			field.value = all[(max(0, slices.Index(all, field.value))+by+len(all))%len(all)]
			return nil
		}
		if value, ok := editText(field.value, key, text); ok {
			field.value = value
		}
	}
	return nil
}

func (f *formField) choice() int {
	return max(0, slices.IndexFunc(f.options, func(o option) bool { return o.value == f.value }))
}

// changed removes what was chosen for another value, e.g. the version of another software
func (f *form) changed(name string) {
	for i := range f.fields {
		if f.fields[i].query != nil && f.fields[i].name != name && (f.fields[i].of == "" || f.fields[i].of == name) {
			f.fields[i].picked = nil
		}
	}
}

// pickField opens the list for a field, and comes back to the form
func (m *model) pickField(field *formField, text string) tea.Cmd {
	f := m.form
	var only *Group
	if field.query != nil {
		var err error
		if only, err = field.query(f); err != nil {
			f.err = err.Error()
			return nil
		}
	}
	title := "Choose the " + strings.ToLower(field.label)
	return m.pickRows(title, field.from, only, field.many, text, func(rows []Row) tea.Cmd {
		field.picked = rows
		f.changed(field.name)
		m.popup = formPopup
		if f.at < len(f.fields)-1 {
			f.at++
		}
		return nil
	})
}

func (m *model) formLines(width int) []string {
	t, f := m.theme, m.form
	wide := 0
	for _, field := range f.fields {
		wide = max(wide, len(field.label))
	}
	var lines []string
	for i, field := range f.fields {
		cursor := i == f.at
		base, bar := lipgloss.NewStyle(), " "
		if cursor {
			base, bar = base.Background(t.row), symBar
		}
		subtle := base.Foreground(t.subtle)
		mark := ""
		if cursor {
			mark = base.Foreground(t.accent).Render("▏")
		}
		space := max(4, width-wide-7)
		value := ""
		switch field.kind {
		case choiceField:
			value = base.Render(clean(field.options[field.choice()].label))
			if cursor {
				value = base.Foreground(t.accent).Render("‹ ") + value + base.Foreground(t.accent).Render(" ›")
			}
		case rowsField:
			switch {
			case len(field.picked) > 0:
				value = base.Render(ansi.Truncate(clean(titles(field.picked)), space, "…"))
			case cursor:
				value = subtle.Render("space opens the list")
			case field.hint != "":
				value = subtle.Render(field.hint)
			case !field.needed:
				value = subtle.Render("any")
			}
		default:
			text := field.value
			if over := ansi.StringWidth(text) - space + 2; over > 0 {
				text = "…" + ansi.TruncateLeft(text, over+1, "")
			}
			value = base.Render(text) + mark
			if field.value == "" {
				hint := field.hint
				if hint == "" && !field.needed {
					hint = "optional"
				}
				if len(field.known) > 0 {
					hint = "any"
					if cursor {
						hint = "← → " + clean(strings.Join(field.known, ", "))
					}
				}
				value += subtle.Render(ansi.Truncate(hint, space-1, "…"))
			}
		}
		label := subtle
		if cursor {
			label = base.Bold(true)
		}
		line := base.Foreground(t.accent).Render(bar) + base.Render(" ") + label.Render(pad(field.label, wide)) + base.Render("   ") + value
		lines = append(lines, line+base.Render(strings.Repeat(" ", max(0, width-ansi.StringWidth(line)))))
	}
	if f.note != "" {
		lines = append(lines, "")
		for _, line := range wrap(f.note, max(6, width-4)) {
			lines = append(lines, "  "+fg(t.subtle).Render(line))
		}
	}
	if f.err != "" {
		lines = append(lines, "")
		for _, line := range wrap(clean(f.err), max(6, width-4)) {
			lines = append(lines, "  "+fg(t.bad).Render(line))
		}
	}
	return lines
}

// ---- menu ----

type menuItem struct {
	key, label, note string
	do               func() tea.Cmd

	// only for the actions of a section
	short   string // for the line with the keys. Empty if it is only in the menu
	reads   bool   // changes nothing, so it is possible in each mode
	deletes bool   // needs a mode which can delete
}

// menu is a list of actions or lists. If the entries have keys, these work at once and "/" starts
// the filter. Otherwise typing filters
type menu struct {
	title  string
	items  []menuItem
	keyed  bool
	typing bool
	groupList
}

func (n *menu) shown() []menuItem {
	return slices.DeleteFunc(slices.Clone(n.items), func(item menuItem) bool {
		text := strings.ToLower(item.label + " " + item.note)
		for word := range strings.FieldsSeq(strings.ToLower(n.filter)) {
			if !strings.Contains(text, word) {
				return true
			}
		}
		return false
	})
}

func (m *model) openMenu(title string, items []menuItem) {
	keyed := slices.ContainsFunc(items, func(item menuItem) bool { return item.key != "" })
	m.menu = &menu{title: title, items: items, keyed: keyed, typing: !keyed}
	m.popup, m.scroll = menuPopup, 0
}

func (m *model) menuKey(key, text string) tea.Cmd {
	items := m.menu.shown()
	if key == "enter" {
		if m.menu.cursor >= len(items) {
			return nil
		}
		m.popup = noPopup
		return items[m.menu.cursor].do()
	}
	if !m.menu.typing {
		switch key {
		case "/":
			m.menu.typing = true
			return nil
		case "esc", "up", "down", "home", "end", "pgup", "pgdown":
		default:
			for _, item := range items {
				if item.key == key {
					m.popup = noPopup
					return item.do()
				}
			}
			return nil
		}
	}
	if key == "esc" && m.menu.keyed && m.menu.typing {
		m.menu.typing, m.menu.filter, m.menu.cursor = false, "", 0
		return nil
	}
	if key == "space" && m.menu.filter == "" {
		return nil
	}
	if !m.menu.groupList.key(key, text, len(items)) && key == "esc" {
		m.popup = noPopup
	}
	return nil
}

func (m *model) menuLines(width int) []string {
	t := m.theme
	var lines []string
	items := m.menu.shown()
	for i, item := range items {
		base, bar := lipgloss.NewStyle(), " "
		if i == m.menu.cursor {
			base, bar = base.Background(t.row).Bold(true), symBar
		}
		line := base.Foreground(t.accent).Render(bar) + base.Render(" "+item.label+"  ") + base.Bold(false).Foreground(t.subtle).Render(item.note)
		color := t.accent
		if m.menu.typing {
			color = t.subtle // the keys are for the filter now
		}
		key := base.Foreground(color).Render(item.key + "  ")
		lines = append(lines, padStyled(line, width-ansi.StringWidth(key), base)+key)
	}
	if len(items) == 0 {
		lines = append(lines, "  "+fg(t.subtle).Render("Nothing matches"))
	}
	return lines
}

// padStyled is pad for a text which has a background
func padStyled(s string, width int, base lipgloss.Style) string {
	s = ansi.Truncate(s, max(0, width), "…")
	return s + base.Render(strings.Repeat(" ", max(0, width-ansi.StringWidth(s))))
}

// ---- rows of another list ----

// picker lets the user choose rows of a list, which is searched as on the main screen
type picker struct {
	*page
	title string
	many  bool
	back  popup
	done  func([]Row) tea.Cmd
}

func (m *model) pickRows(title string, l list, only *Group, many bool, text string, done func([]Row) tea.Cmd) tea.Cmd {
	return m.pickFiltered(title, l, only, nil, many, text, done)
}

func (m *model) pickFiltered(title string, l list, only *Group, filter map[string]string, many bool, text string, done func([]Row) tea.Cmd) tea.Cmd {
	p := newPage(l, m.backend)
	maps.Copy(p.filter, filter)
	p.delay = m.page().delay
	p.only, p.search = only, text
	p.searching = text != ""
	m.picker = &picker{page: p, title: title, many: many, back: m.popup, done: done}
	m.popup = rowsPopup
	return p.load()
}

// pickOf is pickRows for rows which are already there
func (m *model) pickOf(title string, l list, rows []Row, many bool, done func([]Row) tea.Cmd) tea.Cmd {
	p := newPage(l, m.backend)
	p.static = true
	p.setRows(rows)
	m.picker = &picker{page: p, title: title, many: many, back: m.popup, done: done}
	m.popup = rowsPopup
	return nil
}

func (m *model) pickerKey(key, text string) tea.Cmd {
	p := m.picker
	switch key {
	case "up", "down":
		// the last row is one step before the first one, if all of them are known
		switch last := len(p.shown) - 1; {
		case key == "up" && p.cursor == 0 && !p.more:
			p.move(last)
		case key == "down" && p.cursor == last && !p.more:
			p.move(-last)
		case key == "up":
			p.move(-1)
		default:
			p.move(1)
		}
	case "pgup":
		p.move(-10)
	case "pgdown":
		p.move(10)
	case "tab", "space":
		// a space is also part of a search
		if key == "space" && p.search != "" {
			return p.setSearch(p.search + " ")
		}
		if p.many && !p.stale() && p.cursor < len(p.shown) {
			p.toggleMark(p.shown[p.cursor])
			p.move(1)
		}
	case "enter":
		if p.stale() {
			m.early = append(m.early, [2]string{key, text})
			return nil
		}
		if rows := p.selection(); len(rows) > 0 {
			m.popup = noPopup
			return p.done(rows)
		}
	case "esc":
		if p.search != "" {
			return p.setSearch("")
		}
		m.popup, m.picker = p.back, nil
	default:
		if value, ok := editText(p.search, key, text); ok {
			p.cursor = 0
			return p.setSearch(value)
		}
	}
	return nil
}

func (m *model) pickerLines(width int) []string {
	t, p := m.theme, m.picker
	switch {
	case p.loadErr != nil:
		return []string{"  " + fg(t.bad).Render("Could not load: "+clean(p.loadErr.Error()))}
	case p.waiting():
		return []string{"  " + m.spinner() + " " + fg(t.subtle).Render("Loading")}
	case len(p.shown) == 0:
		return []string{"  " + fg(t.subtle).Render(fmt.Sprintf("No %s matches", p.rowNoun()))}
	}
	var lines []string
	for i, row := range p.shown {
		base, bar := lipgloss.NewStyle(), " "
		if i == p.cursor {
			base, bar = base.Background(t.row).Bold(true), symBar
		}
		mark := ""
		if p.many {
			mark = "  "
			if p.isMarked(row.ID) {
				mark = symYes + " "
			}
		}
		more := row.Name
		if len(row.Cells) > 0 {
			more = strings.Join(slices.DeleteFunc(slices.Clone(row.Cells[:min(2, len(row.Cells))]), func(s string) bool { return s == "" }), "  ")
		}
		line := base.Foreground(t.accent).Render(bar+" "+mark) + base.Render(row.Title+"  ") + base.Bold(false).Foreground(t.subtle).Render(more)
		lines = append(lines, padStyled(line, width, base))
	}
	return lines
}
