package main

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// treeState is shared by the rows of a list, and by all alarms or operations
func (m *model) treeState(name string) *treeState {
	if m.treeStates[name] == nil {
		m.treeStates[name] = &treeState{}
	}
	// the built-in fields are shown or hidden in every JSON
	if s := m.treeStates[name]; s.builtIn != m.builtIn {
		s.builtIn = m.builtIn
		s.version++
	}
	return m.treeStates[name]
}

// openTree is the JSON which has the keys, or nil. Its lines are up to date
func (m *model) openTree() *tree {
	if m.popup != noPopup && m.popup != itemPopup {
		return nil
	}
	return m.treeFor(m.popup)
}

// shownTree is the JSON on the page, also when a dialog is over it
func (m *model) shownTree() *tree { return m.treeFor(noPopup) }

func (m *model) treeFor(p popup) *tree {
	switch {
	case p == itemPopup:
		name := "operations"
		if m.item.Severity != "" {
			name = "alarms"
		}
		m.itemTree.lay(m.itemTree.root, m.treeState(name), m.itemHead(m.popupWidth()-2), m.popupWidth()-2)
		return &m.itemTree
	case m.focus == onPage && m.open.section == jsonSection:
		o, root := m.open, &node{}
		var head []string
		if d := m.details[o.key]; d != nil {
			head = m.detailError(d)
			if d.root != nil {
				root = d.root
			}
		}
		if o.json.root != nil && root.kind == 0 {
			root = o.json.root // the filter can be typed before the JSON is there
		}
		o.json.lay(root, m.treeState(o.key.list.noun()), head, m.width-2)
		return &o.json
	}
	return nil
}

func (m *model) openItem(item Item) {
	m.item, m.popup, m.scroll = item, itemPopup, 0
	m.itemTree = tree{root: newTree(linksLast(item.Doc))}
}

// treeKey returns false if the key is not for the JSON
func (m *model) treeKey(v *tree, key, text string) (tea.Cmd, bool) {
	rows := m.pageRows()
	if by, ok := map[string]int{"up": -1, "down": 1, "pgup": -rows, "pgdown": rows, "home": -1 << 30, "end": 1 << 30}[key]; ok {
		v.move(by)
		return nil, true
	}
	// on a page with sections, the arrows go to the next one as everywhere else
	sections := m.popup == noPopup && len(m.open.sections()) > 1
	if v.typing {
		if sections && (key == "tab" || key == "shift+tab") {
			v.typing = false
			return nil, false
		}
		if key == "enter" || key == "tab" || key == "esc" {
			v.typing = false
		}
		if value, ok := editText(v.state.filter, key, text); ok && key != "enter" && key != "tab" {
			v.state.setFilter(value)
			v.cursor, v.lines = 0, nil
		}
		return nil, true
	}
	if sections && (key == "left" || key == "right") {
		return nil, false
	}
	switch key {
	case "b":
		m.builtIn = !m.builtIn
	case "/":
		v.typing = true
		// the next word starts at once
		if f := v.state.filter; f != "" && !strings.HasSuffix(f, " ") {
			v.state.setFilter(f + " ")
		}
	case "k":
		v.move(-1)
	case "j":
		v.move(1)
	case "enter", "space":
		v.toggle()
	case "right", "l":
		v.open()
	case "left", "h":
		v.shut()
	case "z":
		v.foldAll()
	case "-":
		v.hide()
	case "+", "=":
		v.only()
	case "backspace":
		return nil, v.back()
	case "y":
		if n := v.at().n; n != nil {
			return tea.Batch(m.copyText(n.value()), m.notify(noticeGood, "Copied the value of "+n.where())), true
		}
	case "p":
		if n := v.at().n; n != nil && n.sel != "" {
			return tea.Batch(m.copyText(n.sel), m.notify(noticeGood, "Copied the path "+n.sel)), true
		}
	default:
		return nil, false
	}
	return nil, true
}

func (n *node) where() string {
	if n.sel == "" {
		return "the document"
	}
	return n.sel
}

// copyToClipboard asks the terminal to do it, which also works over SSH. The Terminal of macOS
// can't do it
func copyToClipboard(text string) tea.Cmd {
	if runtime.GOOS == "darwin" && os.Getenv("SSH_CONNECTION") == "" {
		return func() tea.Msg {
			cmd := exec.Command("pbcopy")
			cmd.Stdin = strings.NewReader(text)
			_ = cmd.Run()
			return nil
		}
	}
	return tea.SetClipboard(text)
}

// filterLine is above the JSON
func (m *model) filterLine(v *tree, x, y, width int) string {
	t := m.theme
	line := " " + fg(t.subtle).Render("/") + " "
	switch filter := v.state.filter; {
	case v.typing:
		line = " " + fg(t.accent).Bold(true).Render("/") + " " + clean(filter) + fg(t.accent).Render("▏")
		if filter == "" {
			line += fg(t.subtle).Render("name   -hide   =value   .exact.path   c8y_*")
		}
	case filter != "":
		line += bold.Render(clean(filter))
	default:
		line += fg(t.subtle).Render("filter")
	}
	m.zone(x, y, width, 1, func() tea.Cmd { v.typing = true; return nil })
	right := ""
	if shown, all := v.root.count(); shown < all {
		right = fg(t.accent).Render(fmt.Sprintf("%d of %d properties", shown, all)) + " "
	}
	if v.skipped > 0 {
		text := fg(t.subtle).Render(plural(v.skipped, "built-in field") + " hidden")
		if ansi.StringWidth(right)+ansi.StringWidth(text)+16 < width {
			m.zone(x+width-ansi.StringWidth(right)-ansi.StringWidth(text)-2, y, ansi.StringWidth(text), 1, func() tea.Cmd { m.builtIn = true; return nil })
			right = text + "  " + right
		}
	}
	if room := width - ansi.StringWidth(right) - 1; right != "" && room > 12 {
		line = pad(line, room) + " " + right
	}
	return pad(line, width)
}

// treeLines draws the visible lines at a position of the screen
func (m *model) treeLines(v *tree, x, y, width, rows int) []string {
	from := v.show(rows)
	var lines []string
	for i := from; i < min(len(v.lines), from+rows); i++ {
		lines = append(lines, m.treeLine(v, i, width))
		m.zone(x, y+i-from, width, 1, func() tea.Cmd {
			v.cursor, v.typing = i, false
			v.toggle()
			return nil
		})
	}
	if len(v.lines) == len(v.head) && v.root.kind != 0 {
		text := "Nothing matches the filter. Backspace removes its last word."
		if len(v.root.kids) == 0 {
			text = "Empty"
		} else if len(parseFilter(v.state.filter)) == 0 {
			text = "There are only built-in fields. Press b to show them."
		}
		lines = append(lines, "  "+fg(m.theme.subtle).Render(text))
	}
	return lines
}

func (m *model) treeLine(v *tree, i, width int) string {
	t, line, n := m.theme, v.lines[i], v.lines[i].n
	base, bar := lipgloss.NewStyle(), " "
	if i == v.cursor {
		base, bar = base.Background(t.row), symBar
	}
	out := base.Foreground(t.accent).Render(bar)
	fill := func(s string) string {
		s = ansi.Truncate(s, width, "…")
		return s + base.Render(strings.Repeat(" ", max(0, width-ansi.StringWidth(s))))
	}
	if n == nil {
		return pad(out+line.text, width)
	}
	indent := strings.Repeat("  ", n.depth())
	if line.part > 0 {
		return fill(out + base.Render(indent+"    "+line.text))
	}
	arrow, folded := "  ", true
	if v.canFold(n, v.drawn.width) {
		arrow = "▸ "
		if folded = v.isFolded(n); !folded {
			arrow = "▾ "
		}
	}
	out += base.Foreground(t.subtle).Render(indent + arrow)
	if label := n.label(); label != "" {
		style := base.Foreground(t.info)
		if n.name == "" {
			style = base.Foreground(t.subtle)
		}
		if n.hit {
			style = style.Bold(true).Underline(true)
		}
		out += style.Render(label) + base.Foreground(t.subtle).Render(": ")
	}
	value := base
	switch n.kind {
	case '"':
		value = base.Foreground(t.hues[2])
	case 't', 'f':
		value = base.Foreground(t.hues[1])
	case 'n', '{', '[':
		value = base.Foreground(t.subtle)
	default:
		value = base.Foreground(t.hues[3])
	}
	switch {
	case len(n.kids) > 0:
		out += value.Render(n.amount())
		if folded {
			out += value.Render("  " + n.preview(width-ansi.StringWidth(out)-3))
		}
	case folded:
		out += value.Render(ansi.Truncate(n.single(), n.room(width), "…"))
	}
	return fill(out)
}
