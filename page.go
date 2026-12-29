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
	"github.com/tidwall/gjson"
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
	// seen are the values of the loaded rows for the fields of the filter
	seen      map[string][]string
	nameWide  int
	wide      []int // of the columns after the title
	static    bool  // the rows are not from the server, e.g. the software of a device
	old       bool  // something was changed which can be in this list
	loadedAt  time.Time
	groups    []Group
	member    map[string][]string
	memberErr map[string]error
	reading   map[string]bool

	search  string
	filter  map[string]string // the values which are not the usual ones are shown
	picked  *Group            // the group which the filter has
	only    *Group            // show only the rows in this group
	onlyIDs map[string]bool   // nil while loading
	shown   []Row
	matches []Row           // only in a tree: the rows without the branches, also the folded ones
	folded  map[string]bool // the branches of a tree which are folded
	cursor  int
	offset  int
	marked  map[string]Row

	// only for remote lists
	more      bool // the server has another page
	nextPage  int
	typed     int // increases with each change of the search
	delay     time.Duration
	searching bool // the rows are from before the last change of the search

	// the updates by themselves, see live.go
	paused, liveFailed, behind bool
	liveGen                    int                  // of the rows which gone and behind are for
	gone                       map[string]bool      // rows which left the list
	fresh                      map[string]time.Time // when new rows came in
}

type (
	rowsMsg struct {
		page *page
		gen  int
		rows []Row
		err  error
		next bool   // the rows are after the known ones
		text string // the search
		more bool
	}
	// searchMsg comes when the user stopped typing for a moment
	searchMsg struct {
		page  *page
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
	return &page{list: l, backend: backend, filter: l.spec().usualFilter(), member: map[string][]string{}, memberErr: map[string]error{},
		reading: map[string]bool{}, marked: map[string]Row{}, delay: 250 * time.Millisecond}
}

func (s *listSpec) usualFilter() map[string]string {
	values := map[string]string{}
	for _, f := range s.filter {
		values[f.name] = f.value
	}
	return values
}

func (p *page) title() string { return p.list.spec().title }

// rowNoun and groupNoun are what the list shows
func (p *page) rowNoun() string { return p.list.noun() }

func (p *page) groupNoun() string { return p.list.spec().in }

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
	if p.static {
		return nil
	}
	p.gen++
	p.old = false
	p.loading, p.loadErr = true, nil
	p.reading = map[string]bool{}
	p.memberErr = map[string]error{}
	gen, l, backend := p.gen, p.list, p.backend
	if l.remote() {
		// as many as before, so the cursor and the position stay
		one := l.pageSize()
		size := min(2000, max(one, (len(p.all)+one-1)/one*one))
		if p.searching {
			size = one
		}
		p.nextPage = size/one + 1
		return p.find(1, size)
	}
	return tea.Batch(
		func() tea.Msg { rows, err := backend.Rows(l); return rowsMsg{page: p, gen: gen, rows: rows, err: err} },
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
	q := p.query(number, size)
	return func() tea.Msg {
		rows, more, err := backend.Find(q)
		return rowsMsg{page: p, gen: gen, rows: rows, err: err, next: number > 1, more: more, text: q.Text}
	}
}

func (p *page) query(number, size int) Query {
	q := Query{List: p.list, Page: number, Size: size, Filter: p.filter}
	if p.list.searches() {
		q.Text = p.search
	}
	if p.only != nil {
		q.In, q.InFlag, q.Expr = p.only.ID, p.only.Flag, p.only.Query
	}
	return q
}

// searchLimit is the number of rows which are read for a search which the server can't do
const searchLimit = 2000

// limited is true if a search stopped before all rows were read
func (p *page) limited() bool {
	return p.more && p.search != "" && !p.list.searches() && len(p.all) >= searchLimit
}

// findMore reads the next page when the end of the known rows is near
func (p *page) findMore(rows int) tea.Cmd {
	if !p.more || p.loading || p.searching || p.loadErr != nil || p.limited() || p.offset+2*rows < len(p.shown) {
		return nil
	}
	p.nextPage++
	return p.find(p.nextPage-1, p.list.pageSize())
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
	for _, rows := range [][]Row{p.all, p.shown, p.matches} {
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
		p.all, p.shown, p.matches, p.cursor, p.loaded = nil, nil, nil, 0, false
		return p.load()
	}
	p.applyFilter()
	return p.loadOnly()
}

func (p *page) setRows(rows []Row) {
	if p.tree() {
		slices.SortStableFunc(rows, byBranch)
	}
	p.all, p.loaded = rows, true
	p.titleWide, p.nameWide = 0, 0
	p.wide = make([]int, len(p.list.spec().cols))
	p.learn(rows[max(0, len(rows)-2000):])
	exists := map[string]bool{}
	for _, row := range rows {
		exists[row.ID] = true
		p.titleWide = max(p.titleWide, ansi.StringWidth(row.Title))
		p.nameWide = max(p.nameWide, ansi.StringWidth(row.Name))
		for i, cell := range row.Cells {
			if i < len(p.wide) {
				p.wide[i] = max(p.wide[i], ansi.StringWidth(cell))
			}
		}
	}
	if p.tree() {
		p.titleWide += 2 // they are below the branches
	}
	for id := range p.marked {
		// a list can have only the rows of the search
		if !exists[id] && (!p.list.remote() || (!p.more && !p.list.searches())) {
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

// learn remembers the values which can be chosen in the filter, also when a filter hides them later
func (p *page) learn(rows []Row) {
	const most = 40
	for _, f := range p.list.spec().filter {
		if f.path == "" {
			continue
		}
		if p.seen == nil {
			p.seen = map[string][]string{}
		}
		for _, row := range rows {
			value := gjson.GetBytes(row.Doc, f.path).String()
			if value != "" && value == clean(value) && len(p.seen[f.name]) < most && !slices.Contains(p.seen[f.name], value) {
				p.seen[f.name] = append(p.seen[f.name], value)
			}
		}
		slices.Sort(p.seen[f.name])
	}
}

func (p *page) setSearch(text string) tea.Cmd {
	if text == p.search {
		return nil
	}
	p.search = text
	if !p.list.searches() || p.static {
		p.applyFilter()
		return nil
	}
	p.typed++
	p.searching = true
	msg := searchMsg{p, p.typed}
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
	if p.list.searches() && !p.static {
		p.shown = p.all
		p.cursor = max(0, slices.IndexFunc(p.shown, func(row Row) bool { return row.ID == current }))
		return
	}
	for _, row := range p.all {
		if p.only != nil && !p.list.remote() && !p.onlyIDs[row.ID] {
			continue
		}
		state := row.State
		if !p.list.remote() {
			state = p.stateName(row.On)
		}
		text := strings.ToLower(strings.Join(append([]string{row.Title, row.Name, row.Extra, state, row.ID}, row.Cells...), "\n"))
		if slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(text, word) }) {
			continue
		}
		if row.ID == current {
			p.cursor = len(p.shown)
		}
		p.shown = append(p.shown, row)
	}
	if p.tree() {
		p.addBranches(current)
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
	} else if branch, ok := p.branch(); ok {
		return p.inBranch(branch.Title)
	} else if p.cursor < len(p.shown) {
		rows = append(rows, p.shown[p.cursor])
	}
	return rows
}

func (p *page) isMarked(id string) bool { _, ok := p.marked[id]; return ok }

func (p *page) toggleMark(row Row) {
	if row.Branch {
		p.toggleAll(p.inBranch(row.Title))
		return
	}
	if p.isMarked(row.ID) {
		delete(p.marked, row.ID)
	} else {
		p.marked[row.ID] = row
	}
}

// markShown marks all rows of the filter, or removes the marks if all of them have one
func (p *page) markShown() { p.toggleAll(p.rows()) }

// toggleAll selects the rows, or none of them if all are selected already
func (p *page) toggleAll(rows []Row) {
	all := !slices.ContainsFunc(rows, func(row Row) bool { return !p.isMarked(row.ID) })
	for _, row := range rows {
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
	case "up", "down":
		// the last entry is one step before the first one
		if count > 0 {
			by := 1
			if key == "up" {
				by = count - 1
			}
			g.cursor = (g.cursor + by) % count
		}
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

// roll moves the cursor with the wheel of the mouse, which stops at the ends
func (g *groupList) roll(by, count int) { g.cursor = max(0, min(count-1, g.cursor+by)) }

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
