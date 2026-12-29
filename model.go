package main

import (
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/tidwall/gjson"
)

// maxReads is the number of requests for the groups of single rows at the same time
const maxReads = 8

type focus int

const (
	onList focus = iota
	onSearch
	onPanel // the groups at the right
	onPage  // the page of one row
)

type popup int

const (
	noPopup popup = iota
	pickPopup
	confirmPopup
	changesPopup
	helpPopup
	draftPopup // a text which can't be used
	menuPopup  // actions or lists
	formPopup
	rowsPopup // rows of another list
	shellPopup
	resultPopup // the results of operations
	itemPopup   // the JSON of an alarm or operation
	filePopup   // a configuration which the device sent
)

// Session is shown at the top, and decides which changes are possible
type Session struct {
	Host, Tenant, User, Mode string
	Dry                      bool
	// Workers is added to commands for many users. 0 leaves it to the settings of c8y
	Workers int
}

func (s Session) canUpdate() bool { return s.Mode == "dev" || s.Mode == "qual" || s.Mode == "ci" }
func (s Session) canDelete() bool { return s.Mode == "dev" || s.Mode == "ci" }
func (s Session) modeName() string {
	if s.Mode == "" {
		return "prod"
	}
	return s.Mode
}

type noticeKind int

const (
	noticeInfo noticeKind = iota
	noticeGood
	noticeError // stays until the user does something
)

type (
	spinMsg   struct{}
	expireMsg struct{ id int }
)

type model struct {
	backend Backend
	session Session
	width   int
	height  int
	theme   theme
	pages   [listCount]*page
	list    list
	last    []list  // the list of each area which was shown the last time
	trail   []place // the way back from a list which was opened from a row
	focus   focus
	popup   popup

	// The panel. The targets are fixed while it has the focus, so a reload can't change them
	targets []Row
	groups  groupList
	want    map[string]bool

	pick   groupList
	form   *form
	menu   *menu
	picker *picker

	// The dialog
	proposed   *job
	retries    *job   // the failed job which the proposed one repeats
	yes        bool   // the button with the focus
	typed      string // the number which is typed to delete many rows
	fromPopup  popup
	scroll     int
	scrollable int // number of lines which don't fit, set by View

	details  map[detailKey]*detail
	open     *openPage
	view     *viewer    // of the file
	helpOver popup      // the help is over this one
	chart    *chartView // over the page, if it is of its series
	// one update is waited for or read at a time
	liveWaiting, liveBusy bool
	item                  Item
	// treeStates has the filter and the folds of each kind of JSON
	treeStates map[string]*treeState
	builtIn    bool // show the built-in fields in the JSON
	// hideOperations: the page of a device has no panel with the operations
	hideOperations bool
	refresh        int // only the last request to read the page again counts
	file           file
	tempDir        string // has the files which are uploaded
	itemTree       tree
	copyText       func(string) tea.Cmd
	resting        bool
	early          [][2]string // keys which were pressed before the result of a search was there

	draft     *draft
	preparing string // shown while something is read before a dialog
	// openEditor is another function in tests
	openEditor func(draft) tea.Cmd
	// connect runs a command which uses the terminal, and is another function in tests
	connect func(cmd *exec.Cmd, title string) tea.Cmd

	opTarget     opTarget
	shell        string
	shellHistory []string
	shellAt      int
	result       *job

	jobs     []*job
	quitting bool
	// showCommands adds the c8y commands to the dialogs, and prints them at the end
	showCommands bool

	notice     string
	noticeKind noticeKind
	noticeID   int

	spin    int
	ticking bool
	// Times are 0 in tests: no animation, and notices stay
	spinTime    time.Duration
	noticeTime  time.Duration
	restTime    time.Duration // before the details of a row are read
	pollTime    time.Duration // between two questions for the status of an operation
	refreshTime time.Duration // for a page with running operations
	now         func() time.Time

	zones     []zone   // what can be clicked, set by View
	screen    []string // the lines which are shown, set by View
	selecting *textSelection
}

func newModel(backend Backend, session Session) *model {
	m := &model{backend: backend, session: session, width: 80, height: 24, theme: newTheme(true),
		spinTime: 80 * time.Millisecond, noticeTime: 8 * time.Second,
		restTime: 200 * time.Millisecond, pollTime: time.Second, refreshTime: 5 * time.Second, now: time.Now,
		details: map[detailKey]*detail{}, openEditor: runEditor, connect: connectInTerminal,
		treeStates: map[string]*treeState{}, copyText: copyToClipboard}
	for i := range m.pages {
		m.pages[i] = newPage(list(i), backend)
	}
	for _, area := range areas {
		m.last = append(m.last, area.lists[0])
	}
	return m
}

func (m *model) page() *page { return m.pages[m.list] }

func (m *model) Init() tea.Cmd {
	return tea.Batch(tea.RequestBackgroundColor, m.page().load(), m.animate())
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height, m.selecting = msg.Width, msg.Height, nil
	case tea.BackgroundColorMsg:
		m.theme = newTheme(msg.IsDark())
	case spinMsg:
		m.ticking = false
		m.spin++
	case expireMsg:
		if msg.id == m.noticeID {
			m.notice = ""
		}
	case tea.KeyPressMsg:
		selecting := m.selecting != nil && m.selecting.moved
		m.selecting = nil
		if !selecting || msg.String() != "esc" {
			cmd = m.key(msg.String(), msg.Text)
		}
	case tea.PasteMsg:
		cmd = m.paste(clean(msg.Content))
	case tea.MouseClickMsg:
		if msg.Button == tea.MouseLeft && !m.quitting {
			m.mouseDown(msg.X, msg.Y)
		}
	case tea.MouseMotionMsg:
		m.mouseMoved(msg.X, msg.Y)
	case tea.MouseReleaseMsg:
		if !m.quitting {
			cmd = m.mouseUp(msg.X, msg.Y)
		}
	case tea.MouseWheelMsg:
		if m.selecting == nil {
			m.wheel(msg.Button)
		}
	case rowsMsg, groupsMsg, onlyMsg, memberMsg:
		cmd = m.loaded(msg)
	case doneMsg:
		cmd = m.commandDone(msg)
	case afterMsg:
		msg.job.after, msg.job.afterErr = msg.doc, msg.err
		if l := msg.job.list; msg.err == nil && l.remote() {
			m.pages[l].replace(makeRow(l, msg.doc))
		}
	case verifiedMsg:
		msg.job.checked, msg.job.still = true, msg.open
		if msg.err != nil {
			msg.job.problems = append(msg.job.problems, "The result was not checked: "+clean(msg.err.Error()))
		}
	case partMsg:
		m.partRead(msg)
	case chartMsg:
		cmd = m.chartRead(msg)
	case chartTickMsg:
		cmd = m.chartTick(msg)
	case liveTickMsg:
		cmd = m.liveTick(msg)
	case liveMsg:
		cmd = m.liveDone(msg)
	case allMsg:
		cmd = m.allRead(msg)
	case searchMsg:
		if p := msg.page; msg.typed == p.typed {
			cmd = p.load()
		}
	case restMsg:
		cmd = m.rested(msg)
	case refreshMsg:
		m.readAgain(msg)
	case fileMsg:
		cmd = m.fileRead(msg)
	case detailMsg:
		cmd = m.detailRead(msg)
	case reportMsg:
		cmd = m.reported(msg)
	case sshMsg:
		cmd = m.sshEnded(msg)
	case draftMsg:
		m.preparing = ""
		if errors.Is(msg.err, errNothingShown) {
			cmd = m.notify(noticeInfo, msg.err.Error())
		} else if msg.err != nil {
			cmd = m.notify(noticeError, "Could not read the JSON: "+msg.err.Error())
		} else if !m.quitting {
			cmd = m.openEditor(msg.draft)
		}
	case editedMsg:
		cmd = m.edited(msg)
	case currentMsg:
		m.preparing = ""
		cmd = m.confirmEdit(msg)
	case pollMsg:
		cmd = m.readStatus(msg.job)
	case statusMsg:
		cmd = m.statusRead(msg)
	}
	cmd = tea.Batch(cmd, m.pressEarly())
	check := m.checkJob()
	m.page().scrollTo(m.listRows())
	return m, tea.Batch(cmd, check, m.findMore(), m.readMembers(), m.readDetail(), m.readPart(), m.liveSchedule(), m.animate())
}

// loaded stores an answer of the backend, if it is not from before a reload
func (m *model) loaded(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case rowsMsg:
		p := msg.page
		if msg.gen != p.gen {
			return nil
		}
		p.loading, p.loadErr, p.loadedAt = false, msg.err, m.now()
		if msg.err != nil {
			return m.notify(noticeError, fmt.Sprintf("Could not load the %ss: %s", p.rowNoun(), msg.err))
		}
		p.more, p.searching = msg.more, p.list.searches() && msg.text != p.search
		if msg.next {
			p.addRows(msg.rows)
		} else {
			p.setRows(msg.rows)
		}
	case groupsMsg:
		p := m.pages[msg.list]
		if msg.gen != p.gen {
			return nil
		}
		if msg.err != nil {
			return m.notify(noticeError, fmt.Sprintf("Could not load the %ss: %s", p.groupNoun(), msg.err))
		}
		p.groups = msg.groups
	case onlyMsg:
		p := m.pages[msg.list]
		if msg.gen != p.gen || p.only == nil {
			return nil
		}
		if msg.err != nil {
			text := fmt.Sprintf("Could not load the %ss of %s: %s", p.rowNoun(), p.only.Label(), msg.err)
			p.showOnly(nil)
			return m.notify(noticeError, text)
		}
		p.onlyIDs = map[string]bool{}
		for _, id := range msg.ids {
			p.onlyIDs[id] = true
		}
		p.applyFilter()
	case memberMsg:
		p := m.pages[msg.list]
		if msg.gen != p.gen {
			return nil
		}
		delete(p.reading, msg.row)
		if msg.err != nil {
			p.memberErr[msg.row] = msg.err
		} else {
			p.member[msg.row] = msg.groups
		}
	}
	return nil
}

// readMembers reads the groups which are needed now: the ones to check after a change, the ones
// in the panel, then the visible rows and the page below
func (m *model) readMembers() tea.Cmd {
	var cmds []tea.Cmd
	if j := m.current(); j != nil && j.state == jobChecking && !m.pages[j.list].loading {
		cmds = append(cmds, m.pages[j.list].read(j.changedMembers()))
	}
	if p := m.page(); !p.loading && !p.list.remote() {
		if m.focus == onPanel {
			cmds = append(cmds, p.read(m.targets))
		}
		end := min(len(p.shown), p.offset+2*m.listRows())
		// a row which is changed now would only be read for nothing
		cmds = append(cmds, p.read(slices.DeleteFunc(slices.Clone(p.shown[p.offset:end]), func(row Row) bool {
			return m.busy(p.list, row.ID)
		})))
	}
	return tea.Batch(cmds...)
}

// working is true while something moves on the screen
func (m *model) working() bool {
	p := m.page()
	if m.chartShown() && m.chart.loading {
		return true
	}
	if m.focus == onPage {
		if d := m.details[m.open.key]; d != nil && (d.loading || (d.parts[m.open.section] != nil && d.parts[m.open.section].loading)) {
			return true
		}
	}
	if m.popup == rowsPopup && (m.picker.loading || m.picker.searching) {
		return true
	}
	following := slices.ContainsFunc(m.jobs, func(j *job) bool { return j.unfinished() > 0 && !m.now().After(j.followUntil) })
	return p.loading || p.searching || p.waiting() || len(p.reading) > 0 || m.current() != nil || m.preparing != "" || following
}

func (m *model) animate() tea.Cmd {
	if m.ticking || m.spinTime == 0 || !m.working() {
		return nil
	}
	m.ticking = true
	return tea.Tick(m.spinTime, func(time.Time) tea.Msg { return spinMsg{} })
}

func (m *model) notify(kind noticeKind, text string) tea.Cmd {
	m.notice, m.noticeKind = clean(text), kind
	m.noticeID++
	if kind == noticeError || m.noticeTime == 0 {
		return nil
	}
	id := m.noticeID
	return tea.Tick(m.noticeTime, func(time.Time) tea.Msg { return expireMsg{id} })
}

// ---- keys ----

func (m *model) key(key, text string) tea.Cmd {
	if key == "ctrl+c" {
		return m.quit()
	}
	if m.quitting {
		return nil
	}
	if m.preparing != "" {
		return nil // a dialog or the editor opens in a moment
	}
	switch m.popup {
	case pickPopup:
		return m.pickKey(key, text)
	case confirmPopup:
		return m.confirmKey(key)
	case changesPopup:
		return m.changesKey(key)
	case draftPopup:
		return m.draftKey(key)
	case menuPopup:
		return m.menuKey(key, text)
	case formPopup:
		return m.formKey(key, text)
	case rowsPopup:
		return m.pickerKey(key, text)
	case shellPopup:
		return m.shellKey(key, text)
	case resultPopup:
		return m.resultKey(key)
	case filePopup:
		return m.fileKey(key, text)
	case itemPopup:
		m.notice = ""
		if cmd, ok := m.treeKey(m.openTree(), key, text); ok {
			return cmd
		}
		if key == "esc" || key == "q" || key == "backspace" {
			m.popup = noPopup
		}
		return nil
	case helpPopup:
		if !m.scrollKey(key) {
			m.popup, m.helpOver = m.helpOver, noPopup
		}
		return nil
	}
	if m.focus == onList && m.page().stale() {
		switch {
		case key == "esc":
			m.early = nil
		case len(m.early) == 0 && slices.Contains([]string{"/", "q", "?", ":", "1", "2", "3", "4", "tab", "shift+tab"}, key):
			// these are not for a row
		default:
			// otherwise the key would be for a row of the last search. After enter, all keys are
			// for the page which opens
			m.early = append(m.early, [2]string{key, text})
			return nil
		}
	}
	switch m.focus {
	case onPanel:
		return m.panelKey(key, text)
	case onSearch:
		return m.searchKey(key, text)
	case onPage:
		return m.pageKey(key, text)
	}
	return m.listKey(key)
}

// pressEarly does the keys which had to wait
func (m *model) pressEarly() tea.Cmd {
	p := m.page()
	if m.popup == rowsPopup {
		p = m.picker.page
	}
	if len(m.early) == 0 || p.stale() {
		return nil
	}
	keys := m.early
	m.early = nil
	if p.loadErr != nil || len(p.shown) == 0 {
		return nil
	}
	var cmds []tea.Cmd
	for _, key := range keys {
		cmds = append(cmds, m.key(key[0], key[1]))
	}
	return tea.Batch(cmds...)
}

// paste is never read as keys
func (m *model) paste(text string) tea.Cmd {
	switch {
	case m.popup == shellPopup:
		m.shell += text
	case m.popup == pickPopup:
		m.pick = groupList{filter: m.pick.filter + text}
	case m.popup == menuPopup:
		m.menu.groupList, m.menu.typing = groupList{filter: m.menu.filter + text}, true
	case m.popup == rowsPopup:
		return m.picker.setSearch(m.picker.search + text)
	case m.popup == formPopup:
		if field := &m.form.fields[m.form.at]; field.kind == textField {
			field.value += text
		}
	case m.openTree() != nil:
		if v := m.openTree(); v.typing {
			m.treeKey(v, "", text)
		}
	case m.popup == filePopup && m.view.prompt != 0:
		m.view.key("", text)
	case m.popup != noPopup:
	case m.focus == onPage && m.open.typing:
		m.open.setFilter(m.open.search+text, m.open.kind)
	case m.focus == onPanel:
		m.groups = groupList{filter: m.groups.filter + text}
	case m.focus == onSearch:
		return m.page().setSearch(m.page().search + text)
	}
	return nil
}

// findMore reads more rows if the end is near
func (m *model) findMore() tea.Cmd {
	cmd := m.page().findMore(m.listRows())
	if m.popup == rowsPopup {
		m.picker.offset = m.picker.cursor
		cmd = tea.Batch(cmd, m.picker.findMore(findSize/4))
	}
	return cmd
}

// quit waits for the command which runs, as it can't be taken back. The second time it leaves
// at once, and c8y finishes in the background
func (m *model) quit() tea.Cmd {
	if j := m.current(); j != nil && j.state == jobRunning && !m.quitting {
		m.quitting, j.stop = true, true
		m.popup = noPopup
		return nil
	}
	return tea.Quit
}

func (m *model) moveKey(key string) bool {
	p, rows := m.page(), m.listRows()
	by, ok := map[string]int{"up": -1, "down": 1, "pgup": -rows, "pgdown": rows,
		"home": -len(p.shown), "end": len(p.shown)}[key]
	p.move(by)
	return ok
}

func (m *model) searchKey(key, text string) tea.Cmd {
	if m.moveKey(key) {
		return nil
	}
	p := m.page()
	if key == "enter" || key == "tab" || key == "esc" {
		m.focus = onList
		if key != "esc" && p.searching {
			p.typed++ // no need to wait for more text
			return p.load()
		}
	}
	if value, ok := editText(p.search, key, text); ok {
		return p.setSearch(value)
	}
	return nil
}

func (m *model) listKey(key string) tea.Cmd {
	m.notice = ""
	p := m.page()
	if m.moveKey(key) || p.treeKeys(key) {
		return nil
	}
	switch key {
	case "q":
		return m.quit()
	case "k":
		p.move(-1)
	case "j":
		p.move(1)
	case "/":
		m.focus = onSearch
	case "esc":
		switch {
		case p.search != "":
			return p.setSearch("")
		case p.only != nil && len(m.trail) == 0:
			return p.showOnly(nil)
		case p.filtered() && len(m.trail) == 0:
			return p.setFilter(p.list.spec().usualFilter())
		default:
			if len(p.marked) == 0 && len(m.trail) > 0 {
				return m.back()
			}
			p.marked = map[string]Row{}
		}
	case "space":
		if p.cursor < len(p.shown) {
			p.toggleMark(p.shown[p.cursor])
			p.move(1)
		}
	case "a":
		p.markShown()
		if p.more && len(p.marked) > 0 {
			return m.notify(noticeInfo, fmt.Sprintf("Selected the %d which are loaded. A selects all matches", len(p.marked)))
		}
	case "A":
		return m.selectAll()
	case ":":
		m.listMenu()
	case "x":
		return m.actionMenu(p.list, p.selection())
	case "tab", "right", "]":
		return m.showNext(1)
	case "shift+tab", "left", "[":
		return m.showNext(-1)
	case "c":
		m.popup, m.scroll = changesPopup, 0
	case "?":
		m.popup, m.scroll = helpPopup, 0
	case "u":
		return m.undo()
	case "R":
		return m.toggleLive()
	case "r":
		p.member = map[string][]string{}
		return p.load()
	case "1", "2", "3", "4":
		return m.show(m.last[key[0]-'1'])
	case "f":
		if p.list.remote() {
			return m.askFilter()
		}
		if len(p.groups) == 0 {
			return m.notify(noticeError, fmt.Sprintf("The %ss are not loaded. Press r to reload", p.groupNoun()))
		}
		m.popup, m.pick = pickPopup, groupList{}
	case "enter":
		if p.list.remote() {
			return m.enterRow()
		}
		return m.openPanel()
	default:
		if cmd, ok := m.startKey(p.list, key, p.selection()); ok {
			return cmd
		}
	}
	return nil
}

// enterRow opens what is in a row: its page, or a list
func (m *model) enterRow() tea.Cmd {
	p := m.page()
	if p.cursor >= len(p.shown) {
		return nil
	}
	row := p.shown[p.cursor]
	group := byID(row)
	switch p.list {
	case deviceGroupsList:
		return m.drill(devicesList, &group)
	case smartGroupsList:
		group = Group{Name: row.Title, Query: smartQuery(gjson.GetBytes(row.Doc, "c8y_DeviceQueryString").String())}
		return m.drill(devicesList, &group)
	case softwareList:
		return m.drill(softwareVersionsList, &group)
	case firmwareList:
		return m.drill(firmwareVersionsList, &group)
	case rolesList:
		return m.drill(permissionsList, &group)
	case bulkOperationsList:
		group.Flag = "bulkOperationId"
		return m.drill(operationsList, &group)
	}
	m.openRow(p.list, row, overviewSection)
	return nil
}

// place is where the user was before a list was opened from a row
type place struct {
	list   list
	open   *openPage
	only   *Group
	search string
}

// drill shows another list, limited to one row. Escape comes back
func (m *model) drill(l list, only *Group) tea.Cmd {
	from := m.page()
	m.trail = append(m.trail, place{m.list, m.open, from.only, from.search})
	m.list, m.focus, m.open = l, onList, nil
	p := m.pages[l]
	p.search, p.searching, p.filter, p.marked = "", false, l.spec().usualFilter(), map[string]Row{}
	return p.showOnly(only)
}

func (m *model) back() tea.Cmd {
	last := m.trail[len(m.trail)-1]
	m.trail = m.trail[:len(m.trail)-1]
	// the next time the list is complete
	p := m.page()
	p.only, p.all, p.shown, p.matches, p.loaded = nil, nil, nil, nil, false
	m.list, m.open = last.list, last.open
	if m.open != nil {
		m.focus = onPage
		m.outdated(m.open.key.list, m.open.key.id)
	}
	if p = m.page(); p.loaded {
		if p.old {
			return p.load()
		}
		return nil
	}
	p.search = last.search
	return p.showOnly(last.only)
}

func (m *model) show(l list) tea.Cmd {
	if !m.leavePanel() {
		return m.notify(noticeInfo, "First apply the changes with enter, or discard them with escape")
	}
	m.list, m.focus, m.open, m.trail = l, onList, nil, nil
	m.last[l.area()] = l
	if p := m.page(); (!p.loaded || p.old || (p.list.newest() && m.now().Sub(p.loadedAt) > time.Minute)) && !p.loading {
		return p.load()
	}
	return nil
}

// showNext goes to another list of the same area
func (m *model) showNext(by int) tea.Cmd {
	lists := slices.DeleteFunc(slices.Clone(areas[m.list.area()].lists), func(l list) bool { return l.drill() && l != m.list })
	at := slices.Index(lists, m.list)
	return m.show(lists[(at+by+len(lists))%len(lists)])
}

// ---- filter ----

func (p *page) filtered() bool {
	return !maps.Equal(p.filter, p.list.spec().usualFilter())
}

func (p *page) setFilter(values map[string]string) tea.Cmd {
	p.filter = values
	p.all, p.shown, p.matches, p.cursor, p.loaded = nil, nil, nil, 0, false
	return p.load()
}

func (m *model) askFilter() tea.Cmd {
	p := m.page()
	fields := slices.Clone(p.list.spec().filter)
	if len(fields) == 0 {
		return m.notify(noticeInfo, "This list has no filter. Press / to search")
	}
	for i := range fields {
		fields[i].value = p.filter[fields[i].name]
		fields[i].known = p.seen[fields[i].name]
		if fields[i].kind == rowsField && p.only != nil {
			fields[i].picked = []Row{{ID: p.only.ID, Title: p.only.Label()}}
		}
	}
	m.ask(form{title: "Show only", button: "Show", fields: fields, done: func(f *form) tea.Cmd {
		values := map[string]string{}
		for _, field := range f.fields {
			if field.kind == rowsField {
				if row := f.row(field.name); row.ID == "" {
					p.only = nil
				} else if p.only == nil || p.only.ID != row.ID {
					group := byID(row)
					p.only = &group
				}
				continue
			}
			values[field.name] = strings.TrimSpace(field.value)
		}
		return p.setFilter(values)
	}})
	return nil
}

// ---- all matches ----

// allLimit is the number of rows which can be selected at once
const allLimit = 10_000

type allMsg struct {
	page *page
	gen  int
	rows []Row
	more bool
	err  error
}

// selectAll selects everything which matches the search and the filter, also what is not loaded
func (m *model) selectAll() tea.Cmd {
	p := m.page()
	if !p.more {
		for _, row := range p.rows() {
			p.marked[row.ID] = row
		}
		return nil
	}
	m.preparing = "Reading all matches"
	gen, backend := p.gen, p.backend
	q := p.query(1, 2000)
	return func() tea.Msg {
		msg := allMsg{page: p, gen: gen, more: true}
		for msg.more && len(msg.rows) < allLimit && msg.err == nil {
			var rows []Row
			rows, msg.more, msg.err = backend.Find(q)
			msg.rows = append(msg.rows, rows...)
			q.Page++
		}
		return msg
	}
}

func (m *model) allRead(msg allMsg) tea.Cmd {
	m.preparing = ""
	p := msg.page
	if msg.gen != p.gen {
		return nil
	}
	if msg.err != nil {
		return m.notify(noticeError, "Could not read all matches: "+msg.err.Error())
	}
	p.gen++ // a page which is read now is not needed any more
	p.loading, p.more = false, msg.more
	p.nextPage = len(msg.rows)/p.list.pageSize() + 1
	p.all = nil
	p.addRows(msg.rows)
	for _, row := range p.rows() {
		p.marked[row.ID] = row
	}
	if msg.more {
		return m.notify(noticeError, fmt.Sprintf("Only the first %d are selected. There are more", len(p.marked)))
	}
	return m.notify(noticeInfo, fmt.Sprintf("Selected all %s", plural(len(p.marked), p.rowNoun())))
}

func (m *model) readOnly() tea.Cmd {
	return m.notify(noticeError, fmt.Sprintf("Read-only session (mode %s). For changes: c8y --sessionMode dev admin", m.session.modeName()))
}

func (m *model) noRemoving(p *page) string {
	return fmt.Sprintf("Mode %s does not allow removing %ss", m.session.modeName(), p.groupNoun())
}

func (m *model) setEnabled(on bool) tea.Cmd {
	p := m.page()
	rows := p.selection()
	switch {
	case m.list == tenantsList || m.list.remote():
		return m.notify(noticeInfo, "Only users can be enabled and disabled here")
	case !m.session.canUpdate():
		return m.readOnly()
	case !p.loaded || len(rows) == 0:
		return nil
	case m.anyBusy(p.list, rows):
		return m.notify(noticeInfo, "These are still being changed")
	}
	commands := planEnabled(rows, on, m.session.Workers)
	if len(commands) == 0 {
		return m.notify(noticeInfo, fmt.Sprintf("%s already %s", plural(len(rows), "user"), p.stateName(on)))
	}
	m.confirm(&job{list: p.list, commands: commands})
	return nil
}

// ---- panel ----

func (m *model) openPanel() tea.Cmd {
	p := m.page()
	rows := p.selection()
	if len(rows) == 0 {
		return nil
	}
	if len(p.groups) == 0 {
		return m.notify(noticeError, fmt.Sprintf("The %ss are not loaded. Press r to reload", p.groupNoun()))
	}
	m.focus, m.targets, m.want, m.groups = onPanel, rows, map[string]bool{}, groupList{}
	for _, row := range rows {
		delete(p.memberErr, row.ID)
	}
	return nil
}

// leavePanel returns false if there are changes which would be lost
func (m *model) leavePanel() bool {
	if m.focus == onPanel {
		if len(m.want) > 0 {
			return false
		}
		m.focus = onList
	}
	return true
}

// panelRows are the rows which the panel shows
func (m *model) panelRows() []Row {
	if m.focus == onPanel {
		return m.targets
	}
	return m.page().selection()
}

// panelGroups returns the groups of the panel: first the ones which have a row in them. The order
// does not depend on the wanted changes, so nothing moves while they are chosen
func (m *model) panelGroups() []Group {
	p, rows := m.page(), m.panelRows()
	filter := groupList{}
	if m.focus == onPanel {
		filter = m.groups
	}
	var in, out []Group
	for _, group := range filter.match(p.groups) {
		if p.membersIn(rows, group.ID) > 0 {
			in = append(in, group)
		} else {
			out = append(out, group)
		}
	}
	return append(in, out...)
}

func (m *model) panelKey(key, text string) tea.Cmd {
	m.notice = ""
	groups := m.panelGroups()
	switch key {
	case "space":
		if m.groups.cursor < len(groups) {
			return m.toggleGroup(groups[m.groups.cursor])
		}
	case "enter":
		if problem := m.notReady(); problem != nil {
			return problem()
		}
		p := m.page()
		commands := planGroups(p.list, m.targets, p.groups, p.member, m.want)
		if len(commands) == 0 {
			return m.notify(noticeInfo, fmt.Sprintf("Nothing to change. Space adds or removes the %s", p.groupNoun()))
		}
		m.confirm(&job{list: p.list, commands: commands})
	case "tab", "left":
		if !m.leavePanel() {
			return m.notify(noticeInfo, "First apply the changes with enter, or discard them with escape")
		}
	default:
		if m.groups.key(key, text, len(groups)) || key != "esc" {
			return nil
		}
		// escape goes back one step: the filter, the chosen changes, then the list
		if len(m.want) > 0 {
			m.want = map[string]bool{}
		} else {
			m.focus = onList
		}
	}
	return nil
}

// notReady returns the message why the groups can't be changed now
func (m *model) notReady() func() tea.Cmd {
	p := m.page()
	n, err := p.known(m.targets)
	switch {
	case m.anyBusy(p.list, m.targets):
		return func() tea.Cmd { return m.notify(noticeInfo, "These are still being changed") }
	case err != nil:
		return func() tea.Cmd {
			return m.notify(noticeError, fmt.Sprintf("Could not load the %ss: %s", p.groupNoun(), err))
		}
	case n < len(m.targets):
		return func() tea.Cmd { return m.notify(noticeInfo, fmt.Sprintf("Still loading the %ss", p.groupNoun())) }
	}
	return nil
}

// toggleGroup goes through the changes which are possible: unchanged, add all, remove all
func (m *model) toggleGroup(g Group) tea.Cmd {
	if !m.session.canUpdate() {
		return m.readOnly()
	}
	if problem := m.notReady(); problem != nil {
		return problem()
	}
	in := m.page().membersIn(m.targets, g.ID)
	want, changed := m.want[g.ID]
	switch {
	case !changed && in < len(m.targets):
		m.want[g.ID] = true
	case !changed || (want && in > 0):
		if !m.session.canDelete() {
			delete(m.want, g.ID)
			return m.notify(noticeError, m.noRemoving(m.page()))
		}
		m.want[g.ID] = false
	default:
		delete(m.want, g.ID)
	}
	return nil
}

// ---- popups ----

// pickKey chooses the group for the filter of the list
func (m *model) pickKey(key, text string) tea.Cmd {
	groups := m.pick.match(m.page().groups)
	if key == "enter" || key == "space" {
		if m.pick.cursor >= len(groups) {
			return nil
		}
		m.popup = noPopup
		return m.page().showOnly(&groups[m.pick.cursor])
	}
	if !m.pick.key(key, text, len(groups)) && key == "esc" {
		m.popup = noPopup
	}
	return nil
}

func (m *model) confirm(j *job) {
	m.proposed, m.retries, m.yes, m.typed = j, nil, false, ""
	m.fromPopup, m.popup, m.scroll = m.popup, confirmPopup, 0
}

// typeAbove is the number of rows from which deleting needs more than one key
const typeAbove = 10

// mustType returns what the user types to delete many rows
func (j *job) mustType() string {
	n := 0
	for _, cmd := range j.commands {
		if cmd.Gone {
			n += len(cmd.Rows)
		}
	}
	if n < typeAbove {
		return ""
	}
	return strconv.Itoa(n)
}

func (m *model) confirmKey(key string) tea.Cmd {
	if want := m.proposed.mustType(); want != "" {
		switch {
		case key == "backspace" || (len(key) == 1 && key[0] >= '0' && key[0] <= '9' && len(m.typed) < 6):
			m.typed, _ = editText(m.typed, key, strings.TrimPrefix(key, "backspace"))
			return nil
		case key == "enter" && m.typed == want:
			return m.accept()
		case key == "y" || key == "enter" || key == "tab":
			return nil
		}
	}
	switch key {
	case "tab", "shift+tab", "left", "right":
		m.yes = !m.yes
	case "enter":
		// the dialog starts at Cancel: the enter which opened it can't apply it by accident
		if m.yes {
			return m.accept()
		}
		m.popup = m.fromPopup
	case "y":
		return m.accept()
	case "esc", "n", "q":
		m.popup = m.fromPopup
	case "c":
		m.showCommands, m.scroll = !m.showCommands, 0
	default:
		m.scrollKey(key)
	}
	return nil
}

func (m *model) accept() tea.Cmd {
	j := m.proposed
	if m.retries != nil {
		m.retries.retried = true
	}
	m.popup, m.notice = noPopup, ""
	if m.focus != onPage {
		m.focus = onList
	}
	m.want = nil
	// after an operation, the next one is often for the same devices
	if j.undoes == nil && m.retries == nil && !j.sends() {
		m.pages[j.list].marked = map[string]Row{}
	}
	return m.apply(j)
}

func (m *model) changesKey(key string) tea.Cmd {
	switch key {
	case "c":
		m.showCommands, m.scroll = !m.showCommands, 0
	case "y":
		if len(m.jobs) == 0 {
			return nil
		}
		what := "the changes"
		if m.showCommands {
			what = "the commands"
		}
		return m.copied(m.changesText(), what)
	case "r":
		return m.retry()
	case "x":
		m.stopJobs()
	case "esc", "enter", "q":
		m.popup = noPopup
	default:
		m.scrollKey(key)
	}
	return nil
}

func (m *model) scrollKey(key string) bool {
	by, ok := map[string]int{"up": -1, "k": -1, "down": 1, "j": 1, "pgup": -10, "pgdown": 10}[key]
	m.scroll = max(0, min(m.scroll+by, m.scrollable))
	return ok
}

// ---- mouse ----

// zone is a part of the screen which can be clicked
type zone struct {
	x, y, w, h int
	do         func() tea.Cmd
}

func (m *model) click(x, y int) tea.Cmd {
	for _, z := range slices.Backward(m.zones) {
		if x >= z.x && x < z.x+z.w && y >= z.y && y < z.y+z.h {
			return z.do()
		}
	}
	return nil
}

func (m *model) wheel(button tea.MouseButton) {
	key, by, one := "down", 3, 1
	if button == tea.MouseWheelUp {
		key, by, one = "up", -3, -1
	} else if button != tea.MouseWheelDown {
		return
	}
	switch {
	case m.popup == pickPopup:
		m.pick.roll(one, len(m.pick.match(m.page().groups)))
	case m.popup == menuPopup:
		m.menu.roll(one, len(m.menu.shown()))
	case m.popup == rowsPopup:
		m.picker.move(one)
	case m.popup == formPopup:
	case m.popup == filePopup:
		m.view.move(by)
	case m.popup == itemPopup:
		m.openTree().move(by)
	case m.popup != noPopup:
		m.scrollKey(key)
	case m.chartShown():
	case m.focus == onPage:
		m.scrollPage(by)
	case m.focus == onPanel:
		m.groups.roll(one, len(m.panelGroups()))
	default:
		m.page().move(by)
	}
}

// ownUserWarning is shown if the user of the session could lose access
func (m *model) ownUserWarning(commands []Command) string {
	for _, cmd := range commands {
		if _, enabled := find(cmd.Body, "enabled"); cmd.Kind != disableUser && !cmd.removes() && !enabled &&
			(cmd.Sign != symRemove || (cmd.List != usersList && cmd.List != tenantsList)) {
			continue
		}
		for _, row := range cmd.Rows {
			if cmd.Kind == unsubscribeApp || cmd.List == tenantsList {
				if row.ID == m.session.Tenant {
					return fmt.Sprintf("%s is the tenant of this session.", row.Title)
				}
			} else if m.session.User != "" && (strings.EqualFold(row.ID, m.session.User) || strings.EqualFold(row.Title, m.session.User)) {
				return fmt.Sprintf("%s is the user of this session. You could lose access.", row.Title)
			}
		}
	}
	return ""
}
