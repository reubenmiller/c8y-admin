package main

import (
	"fmt"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/tidwall/gjson"
)

// The screen gets the mouse, so the terminal can't select text any more. Dragging does it here, and
// only inside of the box where it started

// textSelection is set while the left button is down
type textSelection struct {
	fromX, fromY, toX, toY int
	moved                  bool
	screen                 []string // does not change while text is selected
	box                    box
}

// box is the inside of a frame on the screen. The ends belong to it
type box struct{ left, top, right, bottom int }

func (m *model) mouseDown(x, y int) {
	m.selecting = &textSelection{fromX: x, fromY: y, toX: x, toY: y, screen: m.screen, box: boxAt(m.screen, x, y)}
}

func (m *model) mouseMoved(x, y int) {
	if s := m.selecting; s != nil && (s.moved || x != s.fromX || y != s.fromY) {
		s.moved = true
		s.toX, s.toY = max(s.box.left, min(s.box.right, x)), max(s.box.top, min(s.box.bottom, y))
	}
}

// mouseUp is a click if the mouse was not moved
func (m *model) mouseUp(x, y int) tea.Cmd {
	s := m.selecting
	if s == nil {
		return nil
	}
	m.mouseMoved(x, y)
	m.selecting = nil
	if !s.moved {
		return m.click(x, y)
	}
	return m.copied(s.text(), "")
}

// copied puts a text in the clipboard and says so. what is for a text which was not selected
func (m *model) copied(text, what string) tea.Cmd {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if what == "" {
		what = quoteText(text)
	}
	// a device can send control characters, which would do something when they are pasted
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, ansi.Strip(text))
	return tea.Batch(m.copyText(text), m.notify(noticeGood, "Copied "+what))
}

func quoteText(text string) string {
	if n := strings.Count(strings.TrimSuffix(text, "\n"), "\n") + 1; n > 1 {
		return plural(n, "line")
	}
	return `"` + ansi.Truncate(strings.TrimSpace(text), 60, "…") + `"`
}

// boxAt finds the smallest frame around a position. Without one, it is only the line
func boxAt(screen []string, x, y int) box {
	cells := make([][]string, len(screen))
	for i, line := range screen {
		cells[i] = cellsOf(ansi.Strip(line))
	}
	at := func(x, y int) string {
		if y < 0 || y >= len(cells) || x < 0 || x >= len(cells[y]) {
			return ""
		}
		return cells[y][x]
	}
	side := func(s string) bool { return s == "│" || s == "┃" }
	width := 0
	if y >= 0 && y < len(cells) {
		width = len(cells[y])
	}
	for left := min(x, width) - 1; left >= 0; left-- {
		if at(left, y) == "╭" {
			// the title is one line, which ends where the frame does
			for right := x + 1; right < width; right++ {
				if at(right, y) == "╮" {
					return box{left + 1, y, right - 1, y}
				}
			}
			break
		}
		top, bottom := y, y
		for side(at(left, top)) {
			top--
		}
		for side(at(left, bottom)) {
			bottom++
		}
		if at(left, top) != "╭" || at(left, bottom) != "╰" {
			continue // the text can have lines too
		}
		for right := x + 1; right < width; right++ {
			if at(right, top) == "╮" && at(right, bottom) == "╯" && side(at(right, y)) {
				return box{left + 1, top + 1, right - 1, bottom - 1}
			}
		}
	}
	return box{0, y, max(0, width-1), y}
}

// cellsOf has one entry for each column. The second column of a wide character is empty
func cellsOf(line string) []string {
	var cells []string
	for len(line) > 0 {
		cluster, width := ansi.FirstGraphemeCluster(line, ansi.GraphemeWidth)
		if cluster == "" {
			break
		}
		line = line[len(cluster):]
		if width == 0 {
			continue
		}
		cells = append(cells, cluster)
		for range width - 1 {
			cells = append(cells, "")
		}
	}
	return cells
}

// span returns the selected columns of a line. The end is not included
func (s *textSelection) span(y int) (int, int, bool) {
	fromX, fromY, toX, toY := s.fromX, s.fromY, s.toX, s.toY
	if toY < fromY || (toY == fromY && toX < fromX) {
		fromX, fromY, toX, toY = toX, toY, fromX, fromY
	}
	if !s.moved || y < fromY || y > toY {
		return 0, 0, false
	}
	from, to := s.box.left, s.box.right
	if y == fromY {
		from = max(from, fromX)
	}
	if y == toY {
		to = min(to, toX)
	}
	return from, to + 1, from <= to
}

// draw shows what is selected
func (s *textSelection) draw(style lipgloss.Style) []string {
	lines := make([]string, len(s.screen))
	for y, line := range s.screen {
		lines[y] = line
		if from, to, ok := s.span(y); ok {
			lines[y] = ansi.Cut(line, 0, from) + "\x1b[m" + style.Render(ansi.Strip(ansi.Cut(line, from, to))) + ansi.Cut(line, to, ansi.StringWidth(line))
		}
	}
	return lines
}

// text returns the selected text without the mark of the cursor, and without the indentation which
// all lines have
func (s *textSelection) text() string {
	var lines []string
	first := 0
	for y, line := range s.screen {
		from, to, ok := s.span(y)
		if !ok {
			continue
		}
		if len(lines) == 0 {
			first = from - s.box.left
		}
		text := ansi.Strip(ansi.Cut(line, from, to))
		if from == s.box.left && strings.HasPrefix(text, symBar) {
			text = " " + strings.TrimPrefix(text, symBar)
		}
		if s.box.top == s.box.bottom {
			text = strings.Trim(text, " ─")
		}
		lines = append(lines, strings.TrimRight(text, " "))
	}
	if len(lines) == 0 {
		return ""
	}
	// the first line can start in the middle
	lines[0] = strings.Repeat(" ", first) + lines[0]
	lines = dedent(lines)
	if len(lines) == 1 {
		return strings.TrimSpace(lines[0])
	}
	if strings.TrimSpace(lines[0]) != "" && first > 0 {
		lines[0] = strings.TrimLeft(lines[0], " ")
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n")
}

func dedent(lines []string) []string {
	indent := -1
	for _, line := range lines {
		if rest := strings.TrimLeft(line, " "); rest != "" && (indent < 0 || len(line)-len(rest) < indent) {
			indent = len(line) - len(rest)
		}
	}
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = line[min(len(line), max(0, indent)):]
	}
	return out
}

// ---- keys ----

// copyAction copies the ids of the rows, one on each line
func copyAction() action {
	return action{key: "y", label: "Copy the ID", reads: true, quiet: true, do: func(m *model, rows []Row) tea.Cmd {
		ids := make([]string, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		if len(ids) == 1 {
			return m.copied(ids[0], "the ID "+ids[0])
		}
		return m.copied(strings.Join(ids, "\n"), fmt.Sprintf("%d IDs", len(ids)))
	}}
}

// outputOf is the whole output of an operation, also what does not fit on the screen
func outputOf(j *job) string {
	var parts []string
	for _, s := range j.sent {
		text := gjson.GetBytes(s.item.Doc, "c8y_Command.result").String()
		if reason := gjson.GetBytes(s.item.Doc, "failureReason").String(); reason != "" {
			text = strings.TrimSpace(reason + "\n" + text)
		}
		if len(j.sent) > 1 {
			text = s.row.Title + " (" + strings.ToLower(s.item.Status) + ")\n" + text
		}
		parts = append(parts, strings.TrimRight(text, "\n"))
	}
	return strings.Join(parts, "\n\n")
}

// changesText is the list of the changes, or their commands as they can be pasted in a shell
func (m *model) changesText() string {
	var lines []string
	if m.showCommands {
		for _, j := range m.jobs {
			for _, c := range j.commands {
				lines = append(lines, c.String())
			}
		}
		return strings.Join(lines, "\n")
	}
	for _, line := range m.changesLines(10000) {
		lines = append(lines, strings.TrimRight(ansi.Strip(line), " "))
	}
	return strings.Join(dedent(lines), "\n")
}
