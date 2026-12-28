package main

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// maxReads is the number of requests for the groups of single users at the same time
const maxReads = 8

type screen int

const (
	listScreen screen = iota
	groupScreen
	confirmScreen
	runScreen
	resultScreen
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

type (
	usersMsg struct {
		gen   int
		users []User
		err   error
	}
	groupsMsg struct {
		gen    int
		groups []Group
		err    error
	}
	memberMsg struct {
		gen    int
		user   string
		groups []string
		err    error
	}
	doneMsg struct{ err error }
)

// failure is a change which did not happen, or an error of c8y
type failure struct {
	title   string
	details []string
}

type model struct {
	backend Backend
	session Session
	width   int
	height  int
	screen  screen

	// loaded data. gen increases with each reload, so late answers are ignored
	gen       int
	loading   bool
	devices   bool
	users     []User
	groups    []Group
	member    map[string][]string
	memberErr map[string]error
	reading   map[string]bool

	// list
	filter  string
	typing  bool
	shown   []User
	cursor  int
	offset  int
	marked  map[string]bool
	message string
	isError bool

	// groups
	targets     []User
	waiting     bool // for the groups of the targets
	groupFilter string
	groupCursor int
	want        map[string]bool

	// confirm, run and result
	back     screen
	commands []Command
	scroll   int
	step     int
	stop     bool
	quit     bool
	checking bool // the list is loaded again after the changes
	errs     []error
	failures []failure
	history  []string
}

func newModel(backend Backend, session Session) *model {
	return &model{
		backend: backend, session: session, width: 80, height: 24, loading: true,
		member: map[string][]string{}, memberErr: map[string]error{}, reading: map[string]bool{},
		marked: map[string]bool{},
	}
}

func (m *model) Init() tea.Cmd { return m.load() }

// load reads the users and groups again. The known memberships are kept
func (m *model) load() tea.Cmd {
	m.gen++
	m.loading = true
	m.reading = map[string]bool{}
	m.memberErr = map[string]error{}
	gen, devices, backend := m.gen, m.devices, m.backend
	return tea.Batch(
		func() tea.Msg { users, err := backend.Users(devices); return usersMsg{gen, users, err} },
		func() tea.Msg { groups, err := backend.Groups(); return groupsMsg{gen, groups, err} },
	)
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyPressMsg:
		cmd = m.key(msg)
	case tea.PasteMsg:
		// a pasted text is never read as keys
		switch {
		case m.screen == listScreen && m.typing:
			m.setFilter(m.filter + clean(msg.Content))
		case m.screen == groupScreen:
			m.groupFilter += clean(msg.Content)
			m.groupCursor = 0
		}
	case usersMsg:
		if msg.gen != m.gen {
			return m, nil
		}
		m.loading = false
		if msg.err != nil {
			m.fail("could not load the users: " + msg.err.Error())
			if m.checking {
				m.finish(false)
			}
			break
		}
		m.setUsers(msg.users)
	case groupsMsg:
		if msg.gen != m.gen {
			return m, nil
		}
		if msg.err != nil {
			m.fail("could not load the groups: " + msg.err.Error())
			break
		}
		m.groups = msg.groups
	case memberMsg:
		if msg.gen != m.gen {
			return m, nil
		}
		delete(m.reading, msg.user)
		if msg.err != nil {
			m.memberErr[msg.user] = msg.err
		} else {
			m.member[msg.user] = msg.groups
		}
	case doneMsg:
		cmd = m.commandDone(msg.err)
	}
	m.clampScroll()
	return m, tea.Batch(cmd, m.readMembers())
}

func (m *model) key(msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()
	if m.screen == runScreen {
		// a command which was sent can't be taken back, so only the next ones are stopped
		if key == "esc" || key == "ctrl+c" {
			m.stop = true
			m.quit = m.quit || key == "ctrl+c"
			if m.checking && m.quit {
				return tea.Quit
			}
		}
		return nil
	}
	if key == "ctrl+c" {
		return tea.Quit
	}
	switch m.screen {
	case groupScreen:
		m.groupKey(key, msg.Text)
	case confirmScreen:
		return m.confirmKey(key)
	case resultScreen:
		switch key {
		case "esc", "enter", "q", "space":
			m.screen = listScreen
		case "up", "k":
			m.scroll--
		case "down", "j":
			m.scroll++
		}
	default:
		return m.listKey(key, msg.Text)
	}
	return nil
}

// ---- list ----

func (m *model) listKey(key, text string) tea.Cmd {
	m.message, m.isError = "", false
	if m.waiting {
		// only the groups of the marked users are missing
		if key == "esc" {
			m.waiting = false
		}
		return nil
	}
	switch key {
	case "up":
		m.move(-1)
		return nil
	case "down":
		m.move(1)
		return nil
	case "pgup":
		m.move(-m.rows())
		return nil
	case "pgdown":
		m.move(m.rows())
		return nil
	case "home":
		m.move(-len(m.shown))
		return nil
	case "end":
		m.move(len(m.shown))
		return nil
	}
	if m.typing {
		switch key {
		case "enter":
			m.typing = false
		case "esc":
			m.typing = false
			m.setFilter("")
		case "backspace":
			m.setFilter(dropLast(m.filter))
		case "ctrl+u":
			m.setFilter("")
		default:
			if text != "" {
				m.setFilter(m.filter + text)
			}
		}
		return nil
	}
	switch key {
	case "q":
		return tea.Quit
	case "k":
		m.move(-1)
	case "j":
		m.move(1)
	case "/":
		m.typing = true
	case "esc":
		if m.filter != "" {
			m.setFilter("")
		} else {
			m.marked = map[string]bool{}
		}
	case "space":
		if m.cursor < len(m.shown) {
			m.toggleMark(m.shown[m.cursor].ID)
			m.move(1)
		}
	case "a":
		m.markShown()
	case "r":
		m.member = map[string][]string{}
		return m.load()
	case "u":
		m.devices = !m.devices
		m.users, m.marked = nil, map[string]bool{}
		m.setFilter("")
		m.move(-m.cursor)
		return m.load()
	case "g", "e", "d":
		if m.loading {
			m.fail("still loading")
			return nil
		}
		m.targets = m.selection()
		if len(m.targets) == 0 {
			m.fail("no user is marked")
			return nil
		}
		if key == "g" {
			if len(m.groups) == 0 {
				m.fail("the groups are not loaded. Press r to reload")
				return nil
			}
			m.waiting = true
			for _, u := range m.targets {
				delete(m.memberErr, u.ID)
			}
			return nil // readMembers opens the groups when all are known
		}
		if !m.session.canUpdate() {
			m.failReadOnly()
			return nil
		}
		enabled := key == "e"
		commands := planEnabled(m.targets, enabled, m.session.Workers)
		if len(commands) == 0 {
			m.message = fmt.Sprintf("%s already %s", plural(len(m.targets), "user"), stateName(enabled))
			return nil
		}
		m.confirm(commands)
	}
	return nil
}

func (m *model) fail(text string) { m.message, m.isError = clean(text), true }

func (m *model) failReadOnly() {
	m.fail(fmt.Sprintf("read-only session (mode %s). For changes: c8y --sessionMode dev admin", m.modeName()))
}

func (m *model) modeName() string {
	if m.session.Mode == "" {
		return "prod"
	}
	return m.session.Mode
}

// selection returns the marked users, also the ones hidden by the filter. Without a mark it
// is the user at the cursor
func (m *model) selection() []User {
	var list []User
	for _, u := range m.users {
		if m.marked[u.ID] {
			list = append(list, u)
		}
	}
	if len(list) == 0 && m.cursor < len(m.shown) {
		list = append(list, m.shown[m.cursor])
	}
	return list
}

func (m *model) toggleMark(id string) {
	if m.marked[id] {
		delete(m.marked, id)
	} else {
		m.marked[id] = true
	}
}

// markShown marks all users of the filter, or removes the marks if all of them have one
func (m *model) markShown() {
	all := true
	for _, u := range m.shown {
		all = all && m.marked[u.ID]
	}
	for _, u := range m.shown {
		if all {
			delete(m.marked, u.ID)
		} else {
			m.marked[u.ID] = true
		}
	}
}

func (m *model) setUsers(users []User) {
	m.users = users
	exists := map[string]bool{}
	for _, u := range users {
		exists[u.ID] = true
	}
	for id := range m.marked {
		if !exists[id] {
			delete(m.marked, id)
		}
	}
	m.applyFilter()
}

func (m *model) setFilter(filter string) {
	m.filter = filter
	m.applyFilter()
}

// applyFilter shows the users which have every word of the filter in their name, email or
// state. The cursor stays on its user if possible
func (m *model) applyFilter() {
	current := ""
	if m.cursor < len(m.shown) {
		current = m.shown[m.cursor].ID
	}
	words := strings.Fields(strings.ToLower(m.filter))
	m.shown = nil
	m.cursor = 0
	for _, u := range m.users {
		text := strings.ToLower(strings.Join([]string{u.UserName, u.Name, u.Email, stateName(u.Enabled)}, "\n"))
		match := true
		for _, word := range words {
			match = match && strings.Contains(text, word)
		}
		if match {
			if u.ID == current {
				m.cursor = len(m.shown)
			}
			m.shown = append(m.shown, u)
		}
	}
	m.move(0)
}

func (m *model) move(by int) {
	m.cursor = max(0, min(m.cursor+by, len(m.shown)-1))
}

func (m *model) clampScroll() {
	rows := m.rows()
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+rows {
		m.offset = m.cursor - rows + 1
	}
	m.offset = max(0, min(m.offset, len(m.shown)-rows))
	m.scroll = max(0, min(m.scroll, len(m.textLines())-m.bodyHeight()))
}

// readMembers reads the groups of the users which are needed now: the ones to change or to
// check first, then the visible rows and the page below
func (m *model) readMembers() tea.Cmd {
	if m.loading {
		return nil
	}
	if m.waiting {
		m.openGroups()
	}
	if m.checking {
		m.checkIfComplete()
	}
	var wanted []User
	switch {
	case m.checking:
		wanted = append(wanted, m.changedMembers()...)
	case m.waiting:
		wanted = append(wanted, m.targets...)
	}
	if !m.checking {
		wanted = append(wanted, m.shown[m.offset:min(len(m.shown), m.offset+2*m.rows())]...)
	}
	var cmds []tea.Cmd
	for _, u := range wanted {
		if len(m.reading) >= maxReads {
			break
		}
		if m.hasMember(u.ID) || m.reading[u.ID] {
			continue
		}
		m.reading[u.ID] = true
		gen, backend := m.gen, m.backend
		cmds = append(cmds, func() tea.Msg {
			groups, err := backend.UserGroups(u.ID)
			return memberMsg{gen, u.ID, groups, err}
		})
	}
	return tea.Batch(cmds...)
}

// hasMember is true if the groups of the user were read, or could not be read
func (m *model) hasMember(id string) bool {
	_, ok := m.member[id]
	return ok || m.memberErr[id] != nil
}

// ---- groups ----

// openGroups shows the groups when they are known for all targets
func (m *model) openGroups() {
	for _, u := range m.targets {
		if err := m.memberErr[u.ID]; err != nil {
			m.waiting = false
			m.fail(fmt.Sprintf("could not load the groups of %s: %s", u.UserName, err))
			return
		}
		if !m.hasMember(u.ID) {
			return
		}
	}
	m.waiting = false
	m.screen = groupScreen
	m.want = map[string]bool{}
	m.groupFilter, m.groupCursor = "", 0
}

func (m *model) shownGroups() []Group {
	var list []Group
	for _, g := range m.groups {
		if strings.Contains(strings.ToLower(g.Name), strings.ToLower(m.groupFilter)) {
			list = append(list, g)
		}
	}
	return list
}

// membersIn is the number of targets which are in the group
func (m *model) membersIn(group string) int {
	n := 0
	for _, u := range m.targets {
		for _, id := range m.member[u.ID] {
			if id == group {
				n++
			}
		}
	}
	return n
}

func (m *model) groupKey(key, text string) {
	m.message, m.isError = "", false
	groups := m.shownGroups()
	switch key {
	case "esc":
		if m.groupFilter != "" {
			m.groupFilter, m.groupCursor = "", 0
			return
		}
		m.screen = listScreen
	case "up":
		m.groupCursor = max(0, m.groupCursor-1)
	case "down":
		m.groupCursor = max(0, min(len(groups)-1, m.groupCursor+1))
	case "space":
		if m.groupCursor < len(groups) {
			m.toggleGroup(groups[m.groupCursor])
		}
	case "enter":
		commands := planGroups(m.targets, m.groups, m.member, m.want)
		if len(commands) == 0 {
			m.message = "nothing to change: space adds or removes a group"
			return
		}
		m.confirm(commands)
	case "backspace":
		m.groupFilter, m.groupCursor = dropLast(m.groupFilter), 0
	case "ctrl+u":
		m.groupFilter, m.groupCursor = "", 0
	default:
		if text != "" {
			m.groupFilter, m.groupCursor = m.groupFilter+text, 0
		}
	}
}

// toggleGroup goes through the changes which are possible: unchanged, add all, remove all
func (m *model) toggleGroup(g Group) {
	if !m.session.canUpdate() {
		m.failReadOnly()
		return
	}
	in := m.membersIn(g.ID)
	want, changed := m.want[g.ID]
	switch {
	case !changed && in < len(m.targets):
		m.want[g.ID] = true
	case !changed || (want && in > 0):
		if !m.session.canDelete() {
			delete(m.want, g.ID)
			m.fail(fmt.Sprintf("mode %s does not allow removing users from a group", m.modeName()))
			return
		}
		m.want[g.ID] = false
	default:
		delete(m.want, g.ID)
	}
}

// ---- confirm and run ----

func (m *model) confirm(commands []Command) {
	m.back = m.screen
	m.commands = commands
	m.scroll = 0
	m.screen = confirmScreen
}

func (m *model) confirmKey(key string) tea.Cmd {
	switch key {
	case "esc", "n", "q":
		m.screen = m.back
	case "up", "k":
		m.scroll--
	case "down", "j":
		m.scroll++
	case "y":
		m.screen = runScreen
		m.step, m.stop, m.quit = 0, false, false
		m.errs, m.failures = nil, nil
		return m.runStep()
	}
	return nil
}

func (m *model) runStep() tea.Cmd {
	cmd, backend := m.commands[m.step], m.backend
	m.history = append(m.history, cmd.String())
	return func() tea.Msg { return doneMsg{backend.Run(cmd.Args())} }
}

func (m *model) commandDone(err error) tea.Cmd {
	m.errs = append(m.errs, err)
	m.step++
	if m.step < len(m.commands) && !m.stop {
		return m.runStep()
	}
	if m.quit {
		return tea.Quit
	}
	// Read everything again, to see what was really changed
	m.checking = true
	for _, u := range m.changedMembers() {
		delete(m.member, u.ID)
	}
	return m.load()
}

// changedMembers returns the users whose groups had to change
func (m *model) changedMembers() []User {
	var list []User
	for _, cmd := range m.commands {
		if cmd.Kind == addToGroup || cmd.Kind == removeFromGroup {
			list = append(list, cmd.Users...)
		}
	}
	return list
}

func (m *model) checkIfComplete() {
	for _, u := range m.changedMembers() {
		if !m.hasMember(u.ID) {
			return
		}
	}
	m.finish(true)
}

// finish compares the reloaded users with the commands. The exit code is not enough: c8y
// changes some of the users, and stops after a number of errors
func (m *model) finish(checked bool) {
	m.checking = false
	m.failures = nil
	var open []Command
	if checked && !m.session.Dry {
		open = unfinished(m.commands, m.users, m.member)
	}
	for _, cmd := range open {
		names := make([]string, 0, len(cmd.Users))
		for _, u := range cmd.Users {
			names = append(names, u.UserName)
		}
		m.failures = append(m.failures, failure{
			title:   fmt.Sprintf("not done: %s for %s", cmd.Describe(), plural(len(names), "user")),
			details: []string{strings.Join(names, ", ")},
		})
	}
	for _, u := range m.changedMembers() {
		if err := m.memberErr[u.ID]; err != nil && checked {
			m.failures = append(m.failures, failure{
				title:   "could not check the groups of " + u.UserName,
				details: []string{clean(err.Error())},
			})
		}
	}
	for i, err := range m.errs {
		if err != nil {
			m.failures = append(m.failures, failure{
				title:   "error of: " + shorten(m.commands[i].String(), 100),
				details: strings.Split(err.Error(), "\n"),
			})
		}
	}
	if !checked {
		m.failures = append(m.failures, failure{title: "the result was not checked", details: []string{m.message}})
	}
	if skipped := len(m.commands) - len(m.errs); skipped > 0 {
		m.failures = append(m.failures, failure{title: fmt.Sprintf("stopped: %s not run", plural(skipped, "command"))})
	}

	// Keep the marks of the users which are not done, to try again
	if checked && !m.session.Dry {
		m.marked = map[string]bool{}
		for _, cmd := range open {
			for _, u := range cmd.Users {
				m.marked[u.ID] = true
			}
		}
	}
	m.scroll = 0
	if len(m.failures) > 0 {
		m.screen = resultScreen
		return
	}
	m.screen = listScreen
	m.message, m.isError = "done: "+summary(m.commands), false
	if m.session.Dry {
		m.message = "dry run, nothing was changed: " + summary(m.commands)
	}
}

func summary(commands []Command) string {
	parts := make([]string, 0, len(commands))
	for _, cmd := range commands {
		parts = append(parts, fmt.Sprintf("%s (%s)", cmd.Describe(), plural(len(cmd.Users), "user")))
	}
	return strings.Join(parts, ", ")
}

func stateName(enabled bool) string {
	if enabled {
		return "enabled"
	}
	return "disabled"
}

func dropLast(s string) string {
	if r := []rune(s); len(r) > 0 {
		return string(r[:len(r)-1])
	}
	return ""
}
