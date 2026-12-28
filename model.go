package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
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
	draftPopup     // a text which can't be used
	operationPopup // the kind of operation
	shellPopup
	resultPopup // the results of operations
	itemPopup   // the JSON of an alarm or operation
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
	pages   [5]*page
	list    list
	focus   focus
	popup   popup

	// The panel. The targets are fixed while it has the focus, so a reload can't change them
	targets []Row
	groups  groupList
	want    map[string]bool

	pick groupList

	// The dialog
	proposed   *job
	retries    *job // the failed job which the proposed one repeats
	yes        bool // the button with the focus
	fromPopup  popup
	scroll     int
	scrollable int // number of lines which don't fit, set by View

	details map[detailKey]*detail
	open    *openPage
	item    Item
	// treeStates has the filter and the folds of each kind of JSON
	treeStates map[string]*treeState
	itemTree   tree
	copyText   func(string) tea.Cmd
	resting    bool
	early      [][2]string // keys which were pressed before the result of a search was there

	draft     *draft
	preparing string // shown while something is read before a dialog
	// openEditor is another function in tests
	openEditor func(draft) tea.Cmd

	opTargets    []Row
	opCursor     int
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

	zones []zone // what can be clicked, set by View
}

func newModel(backend Backend, session Session) *model {
	m := &model{backend: backend, session: session, width: 80, height: 24, theme: newTheme(true),
		spinTime: 80 * time.Millisecond, noticeTime: 8 * time.Second,
		restTime: 200 * time.Millisecond, pollTime: time.Second, refreshTime: 5 * time.Second, now: time.Now,
		details: map[detailKey]*detail{}, openEditor: runEditor,
		treeStates: map[string]*treeState{}, copyText: copyToClipboard}
	for i := range m.pages {
		m.pages[i] = newPage(list(i), backend)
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
		m.width, m.height = msg.Width, msg.Height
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
		cmd = m.key(msg.String(), msg.Text)
	case tea.PasteMsg:
		cmd = m.paste(clean(msg.Content))
	case tea.MouseClickMsg:
		if msg.Button == tea.MouseLeft && !m.quitting {
			cmd = m.click(msg.X, msg.Y)
		}
	case tea.MouseWheelMsg:
		m.wheel(msg.Button)
	case rowsMsg, groupsMsg, onlyMsg, memberMsg:
		cmd = m.loaded(msg)
	case doneMsg:
		cmd = m.commandDone(msg)
	case afterMsg:
		msg.job.after, msg.job.afterErr = msg.doc, msg.err
		if l := msg.job.list; msg.err == nil && l.remote() {
			m.pages[l].replace(inventoryRow(l, msg.doc))
		}
	case searchMsg:
		if p := m.pages[msg.list]; msg.typed == p.typed {
			cmd = p.load()
		}
	case restMsg:
		cmd = m.rested(msg)
	case refreshMsg:
		m.outdated(msg.key.list, msg.key.id)
	case detailMsg:
		cmd = m.detailRead(msg)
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
	return m, tea.Batch(cmd, check, m.page().findMore(m.listRows()), m.readMembers(), m.readDetail(), m.animate())
}

// loaded stores an answer of the backend, if it is not from before a reload
func (m *model) loaded(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case rowsMsg:
		p := m.pages[msg.list]
		if msg.gen != p.gen {
			return nil
		}
		p.loading, p.loadErr = false, msg.err
		if msg.err != nil {
			return m.notify(noticeError, fmt.Sprintf("Could not load the %ss: %s", p.rowNoun(), msg.err))
		}
		p.more, p.searching = msg.more, p.list.remote() && msg.text != p.search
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
	if m.focus == onPage {
		if d := m.details[m.open.key]; d != nil && d.loading {
			return true
		}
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
	case operationPopup:
		return m.operationKey(key)
	case shellPopup:
		return m.shellKey(key, text)
	case resultPopup:
		return m.resultKey(key)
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
			m.popup = noPopup
		}
		return nil
	}
	if m.focus == onList && m.page().stale() {
		switch {
		case key == "esc":
			m.early = nil
		case len(m.early) == 0 && slices.Contains([]string{"/", "q", "?", "1", "2", "3", "4", "5"}, key):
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
	if len(m.early) == 0 || m.page().stale() {
		return nil
	}
	keys := m.early
	m.early = nil
	if m.page().loadErr != nil || len(m.page().shown) == 0 {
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
	case m.openTree() != nil:
		if v := m.openTree(); v.typing {
			m.treeKey(v, "", text)
		}
	case m.popup != noPopup:
	case m.focus == onPanel:
		m.groups = groupList{filter: m.groups.filter + text}
	case m.focus == onSearch:
		return m.page().setSearch(m.page().search + text)
	}
	return nil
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
	if m.moveKey(key) {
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
		case p.only != nil:
			return p.showOnly(nil)
		default:
			p.marked = map[string]Row{}
		}
	case "space":
		if p.cursor < len(p.shown) {
			p.toggleMark(p.shown[p.cursor])
			p.move(1)
		}
	case "a":
		p.markShown()
	case "c":
		m.popup, m.scroll = changesPopup, 0
	case "?":
		m.popup, m.scroll = helpPopup, 0
	case "u":
		return m.undo()
	case "r":
		p.member = map[string][]string{}
		return p.load()
	case "1", "2", "3", "4", "5":
		return m.show(list(key[0] - '1'))
	case "v":
		if rows := p.selection(); len(rows) == 1 {
			m.openRow(p.list, rows[0], jsonSection)
		} else if len(rows) > 1 {
			return m.notify(noticeInfo, "The JSON is shown for one at a time")
		}
	case "s", "o":
		if p.list != devicesList {
			return m.notify(noticeInfo, "Operations are only for devices")
		}
		return m.startOperation(p.selection(), key == "s")
	case "f":
		if p.list == devicesList {
			return tea.Batch(m.show(deviceGroupsList), m.notify(noticeInfo, "Enter shows the devices of a group"))
		}
		if p.list == deviceGroupsList {
			return nil
		}
		if len(p.groups) == 0 {
			return m.notify(noticeError, fmt.Sprintf("The %ss are not loaded. Press r to reload", p.groupNoun()))
		}
		m.popup, m.pick = pickPopup, groupList{}
	case "g", "enter", "tab", "right":
		if p.list.remote() {
			return m.enterRow(key)
		}
		return m.openPanel()
	case "e", "d":
		if key == "e" && (p.list.remote() || p.list == tenantsList) {
			return m.startEdit(p.list, p.selection(), "")
		}
		return m.setEnabled(key == "e")
	}
	return nil
}

// enterRow opens the page of a device, or the devices of a group
func (m *model) enterRow(key string) tea.Cmd {
	p := m.page()
	if key == "g" || p.cursor >= len(p.shown) {
		return nil
	}
	row := p.shown[p.cursor]
	if p.list == devicesList {
		m.openRow(p.list, row, overviewSection)
		return nil
	}
	devices := m.pages[devicesList]
	m.list = devicesList
	devices.search, devices.searching = "", false
	return devices.showOnly(&Group{ID: row.ID, Name: row.Title})
}

func (m *model) show(l list) tea.Cmd {
	if !m.leavePanel() {
		return m.notify(noticeInfo, "First apply the changes with enter, or discard them with escape")
	}
	m.list, m.focus, m.open = l, onList, nil
	if p := m.page(); !p.loaded && !p.loading {
		return p.load()
	}
	return nil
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
	m.proposed, m.retries, m.yes = j, nil, false
	m.fromPopup, m.popup, m.scroll = m.popup, confirmPopup, 0
}

func (m *model) confirmKey(key string) tea.Cmd {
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
	if j.undoes == nil && m.retries == nil && j.commands[0].Kind != sendOperation {
		m.pages[j.list].marked = map[string]Row{}
	}
	return m.apply(j)
}

func (m *model) changesKey(key string) tea.Cmd {
	switch key {
	case "c":
		m.showCommands, m.scroll = !m.showCommands, 0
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
	key, by := "down", 3
	if button == tea.MouseWheelUp {
		key, by = "up", -3
	} else if button != tea.MouseWheelDown {
		return
	}
	switch {
	case m.popup == pickPopup:
		m.pick.key(key, "", len(m.pick.match(m.page().groups)))
	case m.popup == operationPopup:
		m.operationKey(key)
	case m.popup == itemPopup:
		m.openTree().move(by)
	case m.popup != noPopup:
		m.scrollKey(key)
	case m.focus == onPage:
		m.scrollPage(by)
	case m.focus == onPanel:
		m.groups.key(key, "", len(m.panelGroups()))
	default:
		m.page().move(by)
	}
}

// ownUserWarning is shown if the user of the session could lose access
func (m *model) ownUserWarning(commands []Command) string {
	for _, cmd := range commands {
		if _, enabled := find(cmd.Body, "enabled"); cmd.Kind != disableUser && !cmd.removes() && !enabled {
			continue
		}
		for _, row := range cmd.Rows {
			if cmd.Kind == unsubscribeApp {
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
