package main

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// page is one list, with its data and what the user did in it. Each list keeps its own, so
// changing between them is immediate
type page struct {
	list    list
	backend Backend

	// gen increases with each reload, so late answers are ignored
	gen       int
	loading   bool
	loaded    bool
	loadErr   error
	all       []Row
	titleWide int
	nameWide  int
	groups    []Group
	member    map[string][]string
	memberErr map[string]error
	reading   map[string]bool

	search  string
	only    *Group          // show only the rows in this group
	onlyIDs map[string]bool // nil while loading
	shown   []Row
	cursor  int
	offset  int
	marked  map[string]Row

	// only for remote lists
	more      bool // the server has another page
	nextPage  int
	typed     int // increases with each change of the search
	delay     time.Duration
	searching bool // the rows are from before the last change of the search
}

type (
	rowsMsg struct {
		list list
		gen  int
		rows []Row
		err  error
		next bool   // the rows are after the known ones
		text string // the search
		more bool
	}
	// searchMsg comes when the user stopped typing for a moment
	searchMsg struct {
		list  list
		typed int
	}
	// onlyMsg has the rows in the group of the filter
	onlyMsg struct {
		list list
		gen  int
		ids  []string
		err  error
	}
	groupsMsg struct {
		list   list
		gen    int
		groups []Group
		err    error
	}
	memberMsg struct {
		list   list
		gen    int
		row    string
		groups []string
		err    error
	}
)

func newPage(l list, backend Backend) *page {
	return &page{list: l, backend: backend, member: map[string][]string{}, memberErr: map[string]error{},
		reading: map[string]bool{}, marked: map[string]Row{}, delay: 250 * time.Millisecond}
}

func (p *page) title() string {
	return map[list]string{usersList: "Users", deviceUsersList: "Device users", devicesList: "Devices",
		deviceGroupsList: "Device groups", tenantsList: "Tenants"}[p.list]
}

// rowNoun and groupNoun are what the list shows
func (p *page) rowNoun() string { return p.list.noun() }

func (l list) noun() string {
	switch l {
	case tenantsList:
		return "tenant"
	case devicesList:
		return "device"
	case deviceGroupsList:
		return "device group"
	}
	return "user"
}

func (p *page) groupNoun() string {
	if p.list == tenantsList {
		return "application"
	}
	return "group"
}

// rowState is the state of one row as text. It is empty if there is none
func (p *page) rowState(row Row) string {
	if p.list.remote() {
		return row.State
	}
	return p.stateName(row.On)
}

func (p *page) stateName(on bool) string {
	switch {
	case p.list == tenantsList && on:
		return "active"
	case p.list == tenantsList:
		return "inactive"
	case on:
		return "enabled"
	}
	return "disabled"
}

// load reads the rows and groups again. The known memberships are kept
func (p *page) load() tea.Cmd {
	p.gen++
	p.loading, p.loadErr = true, nil
	p.reading = map[string]bool{}
	p.memberErr = map[string]error{}
	gen, l, backend := p.gen, p.list, p.backend
	if l.remote() {
		// as many as before, so the cursor and the position stay
		size := min(2000, max(findSize, (len(p.all)+findSize-1)/findSize*findSize))
		if p.searching {
			size = findSize
		}
		p.nextPage = size/findSize + 1
		return p.find(1, size)
	}
	return tea.Batch(
		func() tea.Msg { rows, err := backend.Rows(l); return rowsMsg{list: l, gen: gen, rows: rows, err: err} },
		func() tea.Msg { groups, err := backend.Groups(l); return groupsMsg{l, gen, groups, err} },
		p.loadOnly(),
	)
}

// stale is true while the server searches: the rows on the screen are not the ones which the user
// asked for
func (p *page) stale() bool {
	return p.list.remote() && p.loadErr == nil && (p.searching || (!p.loaded && p.loading))
}

// find reads one page of a remote list
func (p *page) find(number, size int) tea.Cmd {
	p.loading = true
	gen, backend := p.gen, p.backend
	q := Query{List: p.list, Text: p.search, Page: number, Size: size}
	if p.only != nil {
		q.In = p.only.ID
	}
	return func() tea.Msg {
		rows, more, err := backend.Find(q)
		return rowsMsg{list: q.List, gen: gen, rows: rows, err: err, next: number > 1, more: more, text: q.Text}
	}
}

// findMore reads the next page when the end of the known rows is near
func (p *page) findMore(rows int) tea.Cmd {
	if !p.more || p.loading || p.searching || p.loadErr != nil || p.offset+2*rows < len(p.shown) {
		return nil
	}
	p.nextPage++
	return p.find(p.nextPage-1, findSize)
}

// addRows appends the next page. A row can be there twice if the list changed on the server
func (p *page) addRows(rows []Row) {
	known := map[string]bool{}
	for _, row := range p.all {
		known[row.ID] = true
	}
	p.setRows(append(slices.Clone(p.all), slices.DeleteFunc(rows, func(row Row) bool { return known[row.ID] })...))
}

// replace updates one row which was read again
func (p *page) replace(row Row) {
	for _, rows := range [][]Row{p.all, p.shown} {
		if i := slices.IndexFunc(rows, func(r Row) bool { return r.ID == row.ID }); i >= 0 {
			rows[i] = row
		}
	}
	if _, ok := p.marked[row.ID]; ok {
		p.marked[row.ID] = row
	}
}

// count is the number of rows, e.g. 100+ if the server has more
func (p *page) count() string {
	if p.more {
		return fmt.Sprintf("%d+", len(p.all))
	}
	return fmt.Sprint(len(p.all))
}

// waiting is true while the rows for a new filter are not there yet
func (p *page) waiting() bool {
	return !p.loaded || (p.only != nil && p.onlyIDs == nil && !p.list.remote())
}

// loadOnly reads which rows are in the group of the filter
func (p *page) loadOnly() tea.Cmd {
	if p.only == nil || p.list.remote() {
		return nil
	}
	gen, l, group, backend := p.gen, p.list, p.only.ID, p.backend
	return func() tea.Msg { ids, err := backend.RowsIn(l, group); return onlyMsg{l, gen, ids, err} }
}

func (p *page) showOnly(group *Group) tea.Cmd {
	p.only, p.onlyIDs = group, nil
	if p.list.remote() {
		p.all, p.shown, p.cursor, p.loaded = nil, nil, 0, false
		return p.load()
	}
	p.applyFilter()
	return p.loadOnly()
}

func (p *page) setRows(rows []Row) {
	p.all, p.loaded = rows, true
	p.titleWide, p.nameWide = 0, 0
	exists := map[string]bool{}
	for _, row := range rows {
		exists[row.ID] = true
		p.titleWide = max(p.titleWide, ansi.StringWidth(row.Title))
		p.nameWide = max(p.nameWide, ansi.StringWidth(row.Name))
	}
	for id := range p.marked {
		// a remote list only has the rows of the search
		if !exists[id] && !p.list.remote() {
			delete(p.marked, id)
		}
	}
	for _, row := range rows {
		if _, ok := p.marked[row.ID]; ok {
			p.marked[row.ID] = row
		}
	}
	p.applyFilter()
}

func (p *page) setSearch(text string) tea.Cmd {
	if text == p.search {
		return nil
	}
	p.search = text
	if !p.list.remote() {
		p.applyFilter()
		return nil
	}
	p.typed++
	p.searching = true
	msg := searchMsg{p.list, p.typed}
	return tea.Tick(p.delay, func(time.Time) tea.Msg { return msg })
}

// applyFilter shows the rows which are in the group of the filter, and have every word of the
// search in their name, email, domain or state. The cursor stays on its row if possible
func (p *page) applyFilter() {
	current := ""
	if p.cursor < len(p.shown) {
		current = p.shown[p.cursor].ID
	}
	words := strings.Fields(strings.ToLower(p.search))
	p.shown, p.cursor = nil, 0
	if p.list.remote() {
		p.shown = p.all
		p.cursor = max(0, slices.IndexFunc(p.shown, func(row Row) bool { return row.ID == current }))
		return
	}
	for _, row := range p.all {
		if p.only != nil && !p.onlyIDs[row.ID] {
			continue
		}
		text := strings.ToLower(strings.Join([]string{row.Title, row.Name, row.Extra, p.stateName(row.On)}, "\n"))
		if slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(text, word) }) {
			continue
		}
		if row.ID == current {
			p.cursor = len(p.shown)
		}
		p.shown = append(p.shown, row)
	}
}

func (p *page) move(by int) { p.cursor = max(0, min(p.cursor+by, len(p.shown)-1)) }

// scrollTo keeps the cursor on the screen
func (p *page) scrollTo(rows int) {
	p.move(0)
	p.offset = max(p.cursor-rows+1, min(p.offset, p.cursor))
	p.offset = max(0, min(p.offset, len(p.shown)-rows))
}

// selection returns the marked rows, also the ones hidden by the filter. Without a mark it is
// the row at the cursor
func (p *page) selection() []Row {
	var rows []Row
	if len(p.marked) > 0 {
		rows = slices.SortedFunc(maps.Values(p.marked), func(a, b Row) int {
			return cmp.Or(strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)), strings.Compare(a.ID, b.ID))
		})
	} else if p.cursor < len(p.shown) {
		rows = append(rows, p.shown[p.cursor])
	}
	return rows
}

func (p *page) isMarked(id string) bool { _, ok := p.marked[id]; return ok }

func (p *page) toggleMark(row Row) {
	if p.isMarked(row.ID) {
		delete(p.marked, row.ID)
	} else {
		p.marked[row.ID] = row
	}
}

// markShown marks all rows of the filter, or removes the marks if all of them have one
func (p *page) markShown() {
	all := !slices.ContainsFunc(p.shown, func(row Row) bool { return !p.isMarked(row.ID) })
	for _, row := range p.shown {
		if all {
			delete(p.marked, row.ID)
		} else {
			p.marked[row.ID] = row
		}
	}
}

// read asks for the groups of the rows which are not known yet, in this order
func (p *page) read(rows []Row) tea.Cmd {
	var cmds []tea.Cmd
	for _, row := range rows {
		if len(p.reading) >= maxReads {
			break
		}
		if p.hasMember(row.ID) || p.reading[row.ID] {
			continue
		}
		p.reading[row.ID] = true
		gen, l, id, backend := p.gen, p.list, row.ID, p.backend
		cmds = append(cmds, func() tea.Msg {
			groups, err := backend.GroupsOf(l, id)
			return memberMsg{l, gen, id, groups, err}
		})
	}
	return tea.Batch(cmds...)
}

// hasMember is true if the groups of the row were read, or could not be read
func (p *page) hasMember(id string) bool {
	_, ok := p.member[id]
	return ok || p.memberErr[id] != nil
}

// known counts the rows with known groups, and returns the first error
func (p *page) known(rows []Row) (n int, err error) {
	for _, row := range rows {
		if _, ok := p.member[row.ID]; ok {
			n++
		} else if err == nil {
			err = p.memberErr[row.ID]
		}
	}
	return n, err
}

// membersIn is the number of rows which are in the group
func (p *page) membersIn(rows []Row, group string) int {
	n := 0
	for _, row := range rows {
		if slices.Contains(p.member[row.ID], group) {
			n++
		}
	}
	return n
}

// groupList is a list of groups which is filtered by typing
type groupList struct {
	filter string
	cursor int
}

func (g *groupList) match(groups []Group) []Group {
	var found []Group
	for _, group := range groups {
		if strings.Contains(strings.ToLower(group.Name), strings.ToLower(g.filter)) {
			found = append(found, group)
		}
	}
	return found
}

// key moves the cursor or changes the filter. It returns false if the key is not for the list
func (g *groupList) key(key, text string, count int) bool {
	switch key {
	case "up":
		g.cursor = max(0, g.cursor-1)
	case "down":
		g.cursor = max(0, min(count-1, g.cursor+1))
	case "pgup", "home":
		g.cursor = 0
	case "pgdown", "end":
		g.cursor = max(0, count-1)
	default:
		filter, ok := editText(g.filter, key, text)
		if !ok || (key == "esc" && g.filter == "") {
			return false
		}
		g.filter, g.cursor = filter, 0
	}
	return true
}

// editText changes a text field. It returns false if the key does not edit
func editText(value, key, text string) (string, bool) {
	switch key {
	case "backspace":
		if r := []rune(value); len(r) > 0 {
			return string(r[:len(r)-1]), true
		}
		return "", true
	case "ctrl+u", "esc":
		return "", true
	}
	return value + text, text != ""
}
