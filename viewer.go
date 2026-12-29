package main

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// The view of a text file, with the keys of less and vim: / searches, n and N go to the next and
// previous match, & shows only the lines which match, and : goes to a line.

// ---- what is searched ----

// pattern is a search. A plain text is searched as it is. Capital letters only matter if there is
// one in the pattern, or if exact is set
type pattern struct {
	text         string
	regex, exact bool
	not          bool // of a filter: the lines which do not match
	find         *regexp.Regexp
}

var escapes = regexp.MustCompile(`\\.`)

func newPattern(text string, regex, exact bool) (pattern, error) {
	p := pattern{text: text, regex: regex, exact: exact}
	if text == "" {
		return p, nil
	}
	source, letters := regexp.QuoteMeta(text), text
	if regex {
		source, letters = text, escapes.ReplaceAllString(text, "") // e.g. \S has no capital letter to look for
	}
	if !exact && !strings.ContainsFunc(letters, unicode.IsUpper) {
		source = "(?i)" + source
	}
	find, err := regexp.Compile(source)
	if err != nil {
		var problem *syntax.Error
		if errors.As(err, &problem) {
			err = errors.New(problem.Code.String())
		}
		return p, err
	}
	p.find = find
	return p, nil
}

// newFilter also knows "!" at the start, for the lines which do not match
func newFilter(text string, regex, exact bool) (pattern, error) {
	rest, not := strings.CutPrefix(text, "!")
	p, err := newPattern(rest, regex, exact)
	p.not, p.text = not, text
	return p, err
}

func (p pattern) set() bool { return p.find != nil }

// matches is false for matches without a letter, e.g. of "x*"
func (p pattern) matches(line string) bool {
	at := p.find.FindStringIndex(line)
	if at != nil && at[0] == at[1] {
		return len(p.places(line)) > 0
	}
	return at != nil
}

func (p pattern) places(line string) [][]int {
	if !p.set() || p.not {
		return nil
	}
	return slices.DeleteFunc(p.find.FindAllStringIndex(line, -1), func(at []int) bool { return at[0] == at[1] })
}

// ---- the view ----

const (
	gapRow     = -1 // between lines which are not next to each other
	mostAround = 50
	sideStep   = 16 // columns of ← and →
)

// viewRow is one row of the screen: a part of a line
type viewRow struct{ line, from, to int }

// spot is a place in the file
type spot struct{ line, from int }

func (a spot) compare(b spot) int {
	return cmp.Or(cmp.Compare(a.line, b.line), cmp.Compare(a.from, b.from))
}

var nowhere = spot{-1, 0}

type viewer struct {
	lines   []string // safe for the screen
	longest int

	search, filter pattern
	around         int    // lines which are shown before and after those of the filter
	shown          []int  // the lines which the filter leaves, with gapRow
	hits           []spot // the matches of the search, in the lines which are shown
	hit            int    // the position in hits, or -1

	chop, numbers bool // do not wrap long lines, show the numbers of the lines
	left          int  // the first column, if lines are not wrapped

	rows  []viewRow // for the width and the options in rowsFor
	built string
	most  int  // the most rows until now. The window keeps this size
	top   int  // the first row on the screen
	want  spot // this must be on the screen, or nowhere
	wide  int  // columns for the text
	space int  // rows on the screen

	// the line at the bottom of less: '/', '&' or ':', and 0 while nothing is typed
	prompt            rune
	typed             string
	problem           error
	before            *viewer // to go back to with escape
	past              int     // position in the earlier searches, from the end
	regex, exact      bool    // for what is typed next
	message           string
	searches, filters []string // the earlier ones, the newest last
	matching          int      // lines which match the filter
}

func newViewer(text []byte, last *viewer) *viewer {
	v := &viewer{hit: -1, want: nowhere}
	for line := range strings.SplitSeq(strings.TrimRight(string(text), "\r\n\t "), "\n") {
		line = strings.TrimRight(line, "\r")
		// a progress bar writes the same line again and again
		line = clean(strings.ReplaceAll(line[strings.LastIndex(line, "\r")+1:], "\t", "    "))
		v.lines = append(v.lines, line)
		v.longest = max(v.longest, len(line))
	}
	if last != nil { // what the user chose stays for the next file
		v.chop, v.numbers, v.regex, v.exact = last.chop, last.numbers, last.regex, last.exact
		v.searches, v.filters = last.searches, last.filters
	}
	v.applyFilter()
	return v
}

func (v *viewer) empty() bool { return len(v.lines) == 1 && v.lines[0] == "" }

// applyFilter finds the lines to show
func (v *viewer) applyFilter() {
	v.shown = v.shown[:0:0]
	v.matching = len(v.lines)
	if !v.filter.set() {
		for i := range v.lines {
			v.shown = append(v.shown, i)
		}
	} else {
		v.matching = 0
		next := 0 // the first line which is not shown yet
		for i, line := range v.lines {
			if v.filter.matches(line) == v.filter.not {
				continue
			}
			v.matching++
			from := max(next, i-v.around)
			if v.around > 0 && from > next && len(v.shown) > 0 {
				v.shown = append(v.shown, gapRow)
			}
			for next = from; next <= min(i+v.around, len(v.lines)-1); next++ {
				v.shown = append(v.shown, next)
			}
		}
	}
	v.built = ""
	v.applySearch()
}

// applySearch finds the lines which match. The current one stays, if it is still there
func (v *viewer) applySearch() {
	current := v.current()
	v.hits, v.hit = nil, -1
	if !v.search.set() {
		return
	}
	for _, i := range v.shown {
		if i == gapRow {
			continue
		}
		for _, place := range v.search.places(v.lines[i]) {
			v.hits = append(v.hits, spot{i, place[0]})
		}
	}
	if at, ok := v.firstHit(current); ok {
		v.hit = at
	}
}

// firstHit returns the first match which is not before a spot
func (v *viewer) firstHit(s spot) (int, bool) {
	return slices.BinarySearchFunc(v.hits, s, spot.compare)
}

// current is the match which n and N start from
func (v *viewer) current() spot {
	if v.hit < 0 || v.hit >= len(v.hits) {
		return nowhere
	}
	return v.hits[v.hit]
}

// rowOf returns the row of a spot, or the next one if the filter hides it
func (v *viewer) rowOf(s spot) (row int, exact bool) {
	for i, r := range v.rows {
		if r.line == s.line && r.from <= s.from && (v.chop || s.from < r.to || i+1 == len(v.rows) || v.rows[i+1].line != s.line) {
			return i, true
		}
		if r.line > s.line {
			return i, false
		}
	}
	return len(v.rows), false
}

func (v *viewer) onScreen(s spot) bool {
	row, exact := v.rowOf(s)
	return s != nowhere && exact && row >= v.top && row < v.top+v.space
}

// place is what is looked at, so that it stays on the screen when other lines come or go
func (v *viewer) place() spot {
	if v.want != nowhere { // it is on the screen as soon as this is drawn
		return v.want
	}
	if at := v.current(); v.onScreen(at) {
		return at
	}
	for _, r := range v.rows[min(v.top, len(v.rows)):] {
		if r.line != gapRow {
			return spot{r.line, r.from}
		}
	}
	return spot{}
}

// next goes to a match: from the current one if it is on the screen, else from the screen
func (v *viewer) next(by int) {
	v.message = ""
	if len(v.hits) == 0 {
		return
	}
	place := v.place()
	at, found := v.firstHit(place)
	switch {
	case by > 0 && found && v.current() == place:
		at++
	case by < 0 && !(found && v.current() == place): // from the end of the screen
		if below := v.top + v.space; below < len(v.rows) {
			row := v.rows[below]
			at, _ = v.firstHit(spot{max(row.line, v.rows[below-1].line), row.from})
		} else {
			at = len(v.hits)
		}
		at--
	case by < 0:
		at--
	}
	if at >= len(v.hits) {
		at, v.message = 0, "went on at the top"
	} else if at < 0 {
		at, v.message = len(v.hits)-1, "went on at the end"
	}
	v.hit, v.want = at, v.hits[at]
}

func (v *viewer) move(by int) {
	v.top = max(0, min(v.top+by, len(v.rows)-v.space))
}

// build makes the rows for a width
func (v *viewer) build(width int) {
	if key := fmt.Sprint(width, v.chop, v.numbers); key != v.built {
		if v.built != "" && v.want == nowhere {
			v.want = v.place()
		}
		v.built, v.rows = key, v.rows[:0:0]
		v.wide = max(6, width-v.gutter()-3)
		for _, i := range v.shown {
			if i == gapRow || v.chop {
				v.rows = append(v.rows, viewRow{line: i})
				continue
			}
			from := 0
			for _, part := range cut(v.lines[i], v.wide) {
				v.rows = append(v.rows, viewRow{i, from, from + len(part)})
				from += len(part)
			}
		}
		v.most = max(v.most, len(v.rows))
	}
}

// show moves to the wanted line, if it is not on the screen
func (v *viewer) show(space int) {
	v.space = max(1, space)
	if v.want != nowhere && !v.onScreen(v.want) {
		row, _ := v.rowOf(v.want)
		v.top = row - v.space/3
	}
	if v.chop && v.want != nowhere && v.want.line < len(v.lines) {
		column := ansi.StringWidth(v.lines[v.want.line][:v.want.from])
		if column < v.left || column >= v.left+v.wide*9/10 {
			v.left = max(0, column-v.wide/3)
		}
	}
	v.want = nowhere
	v.move(0)
}

func (v *viewer) gutter() int {
	if !v.numbers {
		return 0
	}
	return len(strconv.Itoa(len(v.lines))) + 2
}

// ---- keys ----

// start opens the prompt
func (v *viewer) start(kind rune) {
	before := *v
	v.prompt, v.typed, v.problem, v.past, v.message, v.before = kind, "", nil, 0, "", &before
	if kind == '&' {
		v.typed = v.filter.text // to change it
	}
}

// change applies what is typed at once. The search goes on from where it was started
func (v *viewer) change() {
	v.problem = nil
	switch v.prompt {
	case '/':
		search, err := newPattern(v.typed, v.regex, v.exact)
		if v.problem = err; err != nil {
			return
		}
		v.search, v.hit = search, -1
		v.applySearch()
		v.top = v.before.top
		if at, _ := v.firstHit(v.before.place()); len(v.hits) > 0 {
			v.hit = at % len(v.hits)
			v.want = v.hits[v.hit]
		}
	case '&':
		filter, err := newFilter(v.typed, v.regex, v.exact)
		if v.problem = err; err != nil {
			return
		}
		v.filter = filter
		v.applyFilter()
		// from where it was started, as nothing may have matched in between
		v.want = v.before.place()
		if at, ok := v.firstHit(v.before.current()); ok {
			v.hit = at
		}
	}
}

// refilter keeps the place in the file
func (v *viewer) refilter() {
	v.want = v.place()
	v.applyFilter()
}

// cancel goes back to before the prompt
func (v *viewer) cancel() {
	regex, exact, before := v.regex, v.exact, v.before
	*v = *before
	v.regex, v.exact, v.built = regex, exact, ""
}

func (v *viewer) accept() {
	kind, typed := v.prompt, strings.TrimSpace(v.typed)
	if v.problem != nil {
		return
	}
	switch {
	case kind == ':':
		n, err := strconv.Atoi(typed)
		if typed != "" && (err != nil || n < 1) {
			v.problem = errors.New("write the number of a line")
			return
		}
		if typed != "" {
			v.want, v.hit = spot{min(n, len(v.lines)) - 1, 0}, -1
		}
	case kind == '/' && v.typed == "": // the last one again, as in less
		if n := len(v.searches); n > 0 && !v.before.search.set() {
			v.typed = v.searches[n-1]
			v.change()
		} else {
			v.cancel()
			v.next(1)
		}
	}
	if typed != "" && kind != ':' {
		list := v.history(kind)
		*list = append(slices.DeleteFunc(slices.Clone(*list), func(s string) bool { return s == v.typed }), v.typed)
	}
	v.prompt, v.before = 0, nil
}

func (v *viewer) history(kind rune) *[]string {
	if kind == '&' {
		return &v.filters
	}
	return &v.searches
}

// earlier brings back what was searched before
func (v *viewer) earlier(by int) {
	past, list := v.past+by, *v.history(v.prompt)
	if v.prompt == ':' || past < 0 || past > len(list) {
		return
	}
	v.past, v.typed = past, ""
	if past > 0 {
		v.typed = list[len(list)-past]
	}
	v.change()
}

func (v *viewer) typeKey(key, text string) {
	switch key {
	case "esc":
		v.cancel()
	case "enter":
		v.accept()
	case "up":
		v.earlier(1)
	case "down":
		v.earlier(-1)
	case "ctrl+r":
		v.regex = !v.regex
		v.change()
	case "ctrl+t":
		v.exact = !v.exact
		v.change()
	case "pgup", "pgdown":
		v.scroll(key)
	default:
		if key == "backspace" && v.typed == "" {
			v.cancel()
			return
		}
		if value, ok := editText(v.typed, key, text); ok {
			v.typed = value
			v.change()
		}
	}
}

func (v *viewer) scroll(key string) bool {
	page := max(1, v.space-1)
	by, ok := map[string]int{"up": -1, "k": -1, "down": 1, "j": 1, "enter": 1, "pgup": -page, "b": -page, "ctrl+b": -page,
		"pgdown": page, "space": page, "ctrl+f": page, "ctrl+u": -page / 2, "ctrl+d": page/2 + 1,
		"home": -1 << 30, "g": -1 << 30, "end": 1 << 30, "G": 1 << 30}[key]
	if ok {
		v.message = ""
		v.show(v.space) // what waits to be drawn
		v.move(by)
	}
	return ok
}

// key returns false if the key has nothing to do with the text
func (v *viewer) key(key, text string) bool {
	if v.prompt != 0 {
		v.typeKey(key, text)
		return true
	}
	if v.scroll(key) {
		return true
	}
	switch key {
	case "/", "&", ":":
		v.start(rune(key[0]))
	case "n", "N":
		if !v.search.set() {
			v.start('/')
			v.accept()
		} else if key == "n" {
			v.next(1)
		} else {
			v.next(-1)
		}
	case "+", "=", "-":
		by := 1
		if key == "-" {
			by = -1
		}
		if around := max(0, min(mostAround, v.around+by)); v.filter.set() && around != v.around {
			v.around = around
			v.refilter()
		}
	case "#":
		v.numbers = !v.numbers
	case "S":
		v.chop, v.left = !v.chop, 0
	case "right", "left":
		if by := map[string]int{"right": sideStep, "left": -sideStep}[key]; v.chop {
			v.left = max(0, min(v.left+by, v.longest-sideStep))
		}
	case "esc", "backspace": // step by step, as in the lists
		switch {
		case v.search.set():
			v.search = pattern{}
			v.applySearch()
		case v.filter.set():
			v.filter, v.around = pattern{}, 0
			v.refilter()
		default:
			return false
		}
	default:
		return false
	}
	return true
}

// ---- drawing ----

// head is the line above the text
func (v *viewer) head(m *model, x, y, width int) string {
	t := m.theme
	subtle, strong := fg(t.subtle).Render, fg(t.accent).Bold(true).Render
	line, right := "", ""
	add := func(text string) { line += "  " + text }
	name := func(p pattern) string {
		text := clean(p.text)
		if p.regex {
			text += subtle(" regex")
		}
		if p.exact {
			text += subtle(" Aa")
		}
		return bold.Render(text)
	}
	matches := func() string {
		switch {
		case v.search.set() && len(v.hits) == 0:
			return fg(t.bad).Render("no match")
		case v.search.set() && v.hit >= 0:
			return fg(t.accent).Render(fmt.Sprintf("%d of %d", v.hit+1, len(v.hits)))
		case v.search.set():
			return fg(t.accent).Render(fmt.Sprintf("%d found", len(v.hits)))
		}
		return ""
	}
	left := func() string {
		return fg(t.accent).Render(fmt.Sprintf("%d of %s", v.matching, plural(len(v.lines), "line")))
	}
	switch v.prompt {
	case 0:
		if v.search.set() {
			add(subtle("/") + " " + name(v.search) + "  " + matches())
			if v.message != "" {
				line += subtle(", " + v.message)
			}
		}
		if v.filter.set() {
			text := subtle("&") + " " + name(v.filter) + "  " + left()
			if v.around > 0 {
				text += subtle(fmt.Sprintf(" and %d around", v.around))
			}
			add(text)
		}
		if line == "" {
			add(subtle("/ search   & only matching lines   : go to line"))
			m.zone(x, y, 11, 1, func() tea.Cmd { v.start('/'); return nil })
			m.zone(x+11, y, 24, 1, func() tea.Cmd { v.start('&'); return nil })
			m.zone(x+35, y, 15, 1, func() tea.Cmd { v.start(':'); return nil })
		} else {
			m.zone(x, y, width, 1, func() tea.Cmd { v.start('/'); return nil })
		}
	default:
		add(strong(string(v.prompt)) + " " + clean(v.typed) + fg(t.accent).Render("▏"))
		if v.typed == "" {
			line += subtle(map[rune]string{'/': "text to find", '&': "show only lines with, or !text for those without", ':': "number of the line"}[v.prompt])
		}
		if v.prompt == ':' {
			break
		}
		option := func(on bool, label string) string {
			if on {
				return lipgloss.NewStyle().Background(t.accent).Foreground(t.onAccent).Bold(true).Render(" " + label + " ")
			}
			return lipgloss.NewStyle().Background(t.chip).Foreground(t.subtle).Render(" " + label + " ")
		}
		right = option(v.regex, "regex ^R") + " " + option(v.exact, "Aa ^T") + " "
		m.zone(x+width-ansi.StringWidth(right), y, 10, 1, func() tea.Cmd { v.typeKey("ctrl+r", ""); return nil })
		m.zone(x+width-8, y, 7, 1, func() tea.Cmd { v.typeKey("ctrl+t", ""); return nil })
		if v.prompt == '/' && v.typed != "" && v.problem == nil {
			right = matches() + "  " + right
		} else if v.prompt == '&' && v.filter.set() && v.problem == nil {
			right = left() + "  " + right
		}
	}
	if v.problem != nil {
		right = fg(t.bad).Render(v.problem.Error()) + "  " + right
	}
	if right == "" {
		return pad(line, width)
	}
	return pad(line, max(0, width-ansi.StringWidth(right)-1)) + " " + right
}

// draw returns the rows on the screen
func (v *viewer) draw(m *model) []string {
	t := m.theme
	if v.empty() {
		return []string{"  " + fg(t.subtle).Render("The file is empty")}
	}
	if len(v.rows) == 0 {
		return []string{"  " + fg(t.subtle).Render("No line matches the filter. Press & to change it, or esc to remove it.")}
	}
	var out []string
	current := v.current()
	currentRow, _ := v.rowOf(current)
	for i := v.top; i < min(len(v.rows), v.top+v.space); i++ {
		row := v.rows[i]
		if row.line == gapRow {
			out = append(out, "  "+fg(t.border).Render(strings.Repeat("┄", min(24, v.wide))))
			continue
		}
		line, number := v.lines[row.line], ""
		if v.chop {
			row.from = len(ansi.Truncate(line, v.left, ""))
			row.to = row.from + len(ansi.Truncate(line[row.from:], v.wide, ""))
		}
		if v.numbers {
			if number = strings.Repeat(" ", v.gutter()); row.from == 0 || v.chop {
				number = fmt.Sprintf("%*d  ", v.gutter()-2, row.line+1)
			}
			number = fg(t.subtle).Render(number)
		}
		style := lipgloss.NewStyle()
		// the lines around the matching ones are not what was asked for
		if v.filter.set() && v.around > 0 && v.filter.matches(line) == v.filter.not {
			style = fg(t.subtle)
		}
		bar := "  "
		if current != nowhere && i == currentRow {
			bar = fg(t.accent).Render(symBar) + " "
		}
		found := func(from int) lipgloss.Style {
			if current == (spot{row.line, from}) {
				return lipgloss.NewStyle().Background(t.accent).Foreground(t.onAccent).Bold(true)
			}
			return style.Foreground(t.accent).Bold(true).Underline(true)
		}
		places := v.search.places(line)
		if !v.search.set() {
			places = v.filter.places(line)
		}
		text := markPlaces(line, row.from, row.to, places, style, found)
		if v.chop && row.to < len(line) {
			text = pad(text, v.wide) + fg(t.subtle).Render("›")
		}
		out = append(out, bar+number+text)
	}
	return out
}

// markPlaces draws a part of a line. The places are sorted
func markPlaces(line string, from, to int, places [][]int, normal lipgloss.Style, found func(from int) lipgloss.Style) string {
	var out strings.Builder
	for _, place := range places {
		start, end := max(place[0], from), min(place[1], to)
		if start >= end {
			continue
		}
		if start > from {
			out.WriteString(normal.Render(line[from:start]))
		}
		out.WriteString(found(place[0]).Render(line[start:end]))
		from = end
	}
	if from < to {
		out.WriteString(normal.Render(line[from:to]))
	}
	return out.String()
}

// position is in the frame, in lines of the file
func (v *viewer) position() string {
	if len(v.rows) <= v.space {
		return ""
	}
	percent := 100 * min(len(v.rows), v.top+v.space) / len(v.rows)
	return fmt.Sprintf("line %d of %d  %d%%", v.rows[v.top].line+1, len(v.lines), percent)
}

// copyLines returns what the filter shows, or nothing without one
func (v *viewer) copyLines() (text string, count int) {
	if !v.filter.set() {
		return "", 0
	}
	var out strings.Builder
	for _, i := range v.shown {
		if i != gapRow {
			out.WriteString(v.lines[i] + "\n")
			count++
		}
	}
	return out.String(), count
}

// ---- in the program ----

func (m *model) viewFile(f file) {
	m.file, m.popup, m.scroll = f, filePopup, 0
	m.view = newViewer(f.text, m.view)
}

func (m *model) fileKey(key, text string) tea.Cmd {
	v := m.view
	m.notice = ""
	if key != "q" || v.prompt != 0 {
		if v.key(key, text) {
			return nil
		}
	}
	switch key {
	case "esc", "q", "backspace":
		m.popup = noPopup
	case "?":
		m.helpOver, m.popup, m.scroll = filePopup, helpPopup, 0
	case "y":
		if text, count := v.copyLines(); count > 0 {
			return m.copied(text, plural(count, "line"))
		}
		return m.copied(string(m.file.text), m.file.item.Title)
	case "w":
		m.popup = noPopup
		data := m.file.text
		return m.saveAs("Save "+m.file.item.Title, m.file.name, func(path string) tea.Cmd { return m.writeFile(path, data) })
	case "e":
		if !m.file.config {
			return nil
		}
		if !m.session.canUpdate() {
			return m.readOnly()
		}
		m.popup = noPopup
		return m.fileRead(fileMsg{file: m.file, edit: true})
	}
	return nil
}

// fileKeys are at the bottom of the screen
func (m *model) fileKeys() (keys, last []string) {
	switch v := m.view; {
	case v.prompt == ':':
		return []string{"enter", "go to the line", "esc", "cancel"}, nil
	case v.prompt != 0:
		return []string{"enter", "keep", "esc", "cancel", "↑↓", "earlier ones", "ctrl+r", "regular expression", "ctrl+t", "match case"}, nil
	case v.search.set():
		keys = []string{"n N", "next, previous", "/", "search", "&", "filter"}
	default:
		keys = []string{"/", "search", "&", "filter"}
	}
	if m.view.filter.set() {
		keys = append(keys, "+ -", "lines around")
	}
	if m.file.config && m.session.canUpdate() {
		keys = append(keys, "e", "edit and send")
	}
	return append(keys, "S", cmp.Or(map[bool]string{true: "wrap"}[m.view.chop], "no wrap"), "#", "numbers", "y", "copy", "w", "save"), []string{"esc", "close", "?", "help"}
}

// fileHelp is a part of the help
var fileHelp = [][2]string{
	{"", "Logs, configurations and other files"},
	{"/  n  N", "search, next and previous match. ↑ brings back earlier searches"},
	{"&", "show only the lines which match. !text shows those which do not"},
	{"+  -", "more or fewer lines around those of the filter"},
	{"ctrl+r", "while you type: regular expression, e.g. error|warn or \\btimeout=\\d+"},
	{"ctrl+t", "while you type: match case. Otherwise it only matters if you type a capital letter"},
	{":  g  G", "go to a line, to the start, to the end"},
	{"space  b", "one page down, up. ctrl+d and ctrl+u: half a page"},
	{"S  ← →", "wrap long lines or not, and move sideways"},
	{"#", "numbers of the lines"},
	{"y  w", "copy the file or the lines of the filter, save the whole file"},
	{"esc", "clear the search, then the filter, then close"},
}
