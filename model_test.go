package main

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// fakeBackend is a tenant in memory, which understands the commands of plan.go
type fakeBackend struct {
	tenants []Row
	users   []Row
	groups  []Group
	member  map[string][]string
	broken  map[string]bool // users which can't be changed
	ran     []string
	reads   int
	readErr error
	onlyErr error
	apps    []Group

	docs       map[string]string // JSON of devices, groups and users
	finds      []Query
	activity   Activity
	operations map[string]string // JSON by id
	noFind     error

	measurements [][]byte
	configEvents map[string][]byte // the event of each type
	files        map[string]string // by the id of the event
	stored       string
	mu           sync.Mutex
	answers      map[string]string // JSON by the path of the request
	asked        []string
	noStore      bool                       // the repository takes no files
	lists        map[list]map[string]string // JSON of the rows of the other lists
}

func (b *fakeBackend) Find(q Query) ([]Row, bool, error) {
	b.finds = append(b.finds, q)
	if b.noFind != nil {
		return nil, false, b.noFind
	}
	if q.List.isUsage() {
		rows, err := usageRows(b.Read, q, time.Date(2026, 12, 28, 10, 30, 0, 0, time.UTC))
		return rows, false, err
	}
	var rows []Row
	if q.List.grid() {
		for _, id := range slices.Sorted(maps.Keys(b.lists[q.List])) {
			rows = append(rows, makeRow(q.List, []byte(b.lists[q.List][id])))
		}
		from := min(len(rows), (q.Page-1)*q.Size)
		to := min(len(rows), from+q.Size)
		return rows[from:to], to < len(rows), nil
	}
	for _, id := range slices.Sorted(maps.Keys(b.docs)) {
		doc := []byte(b.docs[id])
		if gjson.GetBytes(doc, "c8y_IsDeviceGroup").Exists() != (q.List == deviceGroupsList) || gjson.GetBytes(doc, "userName").Exists() {
			continue
		}
		row := inventoryRow(q.List, doc)
		if !strings.Contains(strings.ToLower(row.Title), strings.ToLower(q.Text)) || (q.In != "" && gjson.GetBytes(doc, "in").String() != q.In) {
			continue
		}
		rows = append(rows, row)
	}
	from := min(len(rows), (q.Page-1)*q.Size)
	to := min(len(rows), from+q.Size)
	return rows[from:to], to < len(rows), nil
}
func (b *fakeBackend) Doc(l list, id string) ([]byte, error) {
	docs := b.docs
	if l.grid() {
		docs = b.lists[l]
	}
	if doc, ok := docs[id]; ok {
		return []byte(doc), nil
	}
	return nil, errGone
}
func (b *fakeBackend) Measurements(string) ([][]byte, error) { return b.measurements, nil }
func (b *fakeBackend) Configurations(string, []string) (map[string][]byte, error) {
	return b.configEvents, nil
}
func (b *fakeBackend) File(event string) ([]byte, error) {
	if text, ok := b.files[event]; ok {
		return []byte(text), nil
	}
	return nil, errors.New("not found")
}
func (b *fakeBackend) Binary(id string) ([]byte, error) { return b.File("binary " + id) }

// Read answers with b.answers, by the path. b.asked has the whole requests
func (b *fakeBackend) Read(path string, params url.Values) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(params) > 0 {
		b.asked = append(b.asked, path+"?"+params.Encode())
	} else {
		b.asked = append(b.asked, path)
	}
	if answer, ok := b.answers[path]; ok {
		return []byte(answer), nil
	}
	return nil, errGone
}
func (b *fakeBackend) Command(args ...string) (*exec.Cmd, error) {
	return exec.Command("c8y", args...), nil // is never run in tests
}
func (b *fakeBackend) Activity(string) (Activity, error) { return b.activity, nil }
func (b *fakeBackend) Operations(ids []string) ([]Item, error) {
	var items []Item
	for _, id := range ids {
		doc := []byte(b.operations[id])
		items = append(items, Item{ID: id, Status: gjson.GetBytes(doc, "status").String(), Doc: doc})
	}
	return items, nil
}

func (b *fakeBackend) Rows(l list) ([]Row, error) {
	devices := l == deviceUsersList
	if b.readErr != nil {
		return nil, b.readErr
	}
	if l == tenantsList {
		return b.tenants, nil
	}
	return slices.DeleteFunc(slices.Clone(b.users), func(u Row) bool {
		return strings.HasPrefix(u.Title, devicePrefix) != devices
	}), nil
}
func (b *fakeBackend) Groups(l list) ([]Group, error) {
	if l == tenantsList {
		return b.apps, nil
	}
	return b.groups, nil
}
func (b *fakeBackend) RowsIn(_ list, group string) ([]string, error) {
	if b.onlyErr != nil {
		return nil, b.onlyErr
	}
	var ids []string
	for id, groups := range b.member {
		if slices.Contains(groups, group) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}
func (b *fakeBackend) GroupsOf(_ list, id string) ([]string, error) {
	b.reads++
	return slices.Clone(b.member[id]), nil
}
func (b *fakeBackend) Run(args []string, stdin string) (string, error) {
	b.ran = append(b.ran, strings.Join(args, " "))
	if stdin != "" {
		b.ran[len(b.ran)-1] += " < " + strings.Join(strings.Fields(stdin), " ")
	}
	flag := func(name string) string {
		if i := slices.Index(args, name); i >= 0 {
			return args[i+1]
		}
		return ""
	}
	if out, err, ok := b.runOnLists(args, stdin); ok {
		return out, err
	}
	var failed []string
	ids := strings.Split(flag("--id")+flag("--user")+flag("--tenant"), ",")
	if ids[0] == "-" {
		ids = strings.Fields(stdin)
	}
	if args[0] == "configuration" && args[1] == "create" {
		if b.noStore {
			return "", &commandError{messages: []string{"no space"}, err: errors.New("exit status 4")}
		}
		text, _ := os.ReadFile(flag("--file"))
		b.stored = string(text)
		return `{"id":"77","url":"https://x/new"}` + "\n", nil
	}
	if args[0] == "operations" {
		out := ""
		for _, id := range strings.Fields(strings.ReplaceAll(flag("--device")+" "+stdin, ",", " ")) {
			if id == "-" {
				continue
			}
			if b.broken[id] {
				failed = append(failed, id+" is broken")
				continue
			}
			out += fmt.Sprintf(`{"id":"op%s","deviceId":"%s","status":"PENDING"}`+"\n", id, id)
		}
		if len(failed) > 0 {
			return out, &commandError{messages: failed, err: errors.New("exit status 4")}
		}
		return out, nil
	}
	if data := flag("--data"); data != "" && !b.broken[ids[0]] {
		now, _ := fields([]byte(b.docs[ids[0]]))
		change, _ := fields([]byte(data))
		for _, f := range change {
			now = slices.DeleteFunc(now, func(o field) bool { return o.name == f.name })
			if string(f.value) != "null" {
				now = append(now, f)
			}
		}
		b.docs[ids[0]] = string(object(now))
		return "", nil
	}
	for _, id := range ids {
		if b.broken[id] {
			failed = append(failed, id+" is broken")
			continue
		}
		for i := range b.users {
			if b.users[i].ID == id && args[1] == "update" {
				b.users[i].On = slices.Contains(args, "--enabled=true")
			}
		}
		for _, g := range slices.Concat(b.groups, b.apps) {
			if ref := flag("--group") + flag("--application"); g.Name != ref && g.ID != ref {
				continue
			}
			b.member[id] = slices.DeleteFunc(b.member[id], func(s string) bool { return s == g.ID })
			if args[1] == "addUserToGroup" || args[2] == "enable" {
				b.member[id] = append(b.member[id], g.ID)
			}
		}
	}
	if len(failed) > 0 {
		return "", &commandError{messages: failed, err: errors.New("exit status 4")}
	}
	return "", nil
}

// runOnLists changes or deletes rows of the lists which are only described by a listSpec
func (b *fakeBackend) runOnLists(args []string, stdin string) (string, error, bool) {
	at := slices.IndexFunc(args, func(s string) bool { return s == "--id" || s == "--key" })
	if at < 0 {
		return "", nil, false
	}
	ids := []string{args[at+1]}
	if ids[0] == "-" {
		ids = strings.Fields(stdin)
	}
	category := ""
	if i := slices.Index(args, "--category"); i >= 0 {
		category = args[i+1] + "/"
	}
	var failed []string
	found := false
	for _, docs := range b.lists {
		for _, id := range ids {
			id = category + id
			doc, ok := docs[id]
			if !ok {
				continue
			}
			found = true
			if b.broken[id] {
				failed = append(failed, id+" is broken")
				continue
			}
			for i, arg := range args {
				if name, ok := strings.CutPrefix(arg, "--"); ok && i > at+1 && i+1 < len(args) && slices.Contains([]string{"status", "severity", "value"}, name) {
					doc, _ = sjson.Set(doc, name, args[i+1])
				}
			}
			docs[id] = doc
			switch {
			case slices.Contains(args, "delete"):
				delete(docs, id)
			case slices.Contains(args, "cancel"):
				docs[id], _ = sjson.Set(doc, "status", "FAILED")
			}
		}
	}
	if len(failed) > 0 {
		return "", &commandError{messages: failed, err: errors.New("exit status 4")}, true
	}
	return "", nil, found
}

func newFake() *fakeBackend {
	b := &fakeBackend{
		groups: []Group{{ID: "1", Name: "admins"}, {ID: "2", Name: "operators"}, {ID: "3", Name: "readers"}},
		apps:   []Group{{ID: "10", Name: "cockpit"}, {ID: "11", Name: "oee", SameName: true}, {ID: "12", Name: "oee", SameName: true}},
		tenants: []Row{
			{ID: "t100", Title: "t100", Name: "Acme", Extra: "acme.example.com", On: true},
			{ID: "t200", Title: "t200", Name: "Beta Works", Extra: "beta.example.com", On: false},
			{ID: "t300", Title: "t300", Name: "Core", Extra: "core.example.com", On: true},
		},
		member: map[string][]string{"adoe": {"3"}, "bkim": {}, "clee": {"2", "3"},
			"t100": {"10"}, "t200": {}, "t300": {"10", "99"}},
		broken: map[string]bool{},
		users: []Row{
			{ID: "adoe", Title: "adoe", Name: "Alex Doe", Extra: "adoe@example.com", On: true},
			{ID: "bkim", Title: "bkim", Name: "Bo Kim", Extra: "bkim@example.com", On: true},
			{ID: "clee", Title: "clee", Name: "Casey Lee", Extra: "clee@example.com", On: false},
			{ID: "device_1", Title: "device_1", Name: "", Extra: "", On: true},
		},
	}
	return b
}

// drain runs commands and their messages until nothing is left, as the program does
func drain(m *model, cmd tea.Cmd) (quit bool) {
	queue := []tea.Cmd{cmd}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		if next == nil {
			continue
		}
		switch msg := next().(type) {
		case nil:
		case tea.BatchMsg:
			queue = append(queue, msg...)
		case tea.QuitMsg:
			quit = true
		default:
			_, c := m.Update(msg)
			queue = append(queue, c)
		}
	}
	return quit
}

func start(b *fakeBackend, mode string) *model {
	m := newModel(b, Session{Host: "https://example.cumulocity.com", Tenant: "t1", User: "adoe", Mode: mode})
	m.spinTime, m.noticeTime, m.restTime, m.pollTime, m.refreshTime = 0, 0, 0, 0, 0 // no waiting in tests
	for _, p := range m.pages {
		p.delay = 0
	}
	m.list = usersList
	m.Update(tea.WindowSizeMsg{Width: 130, Height: 24})
	drain(m, m.Init())
	return m
}

func keyMsg(name string) tea.KeyPressMsg {
	codes := map[string]rune{"esc": tea.KeyEscape, "enter": tea.KeyEnter, "up": tea.KeyUp, "down": tea.KeyDown,
		"backspace": tea.KeyBackspace, "pgdown": tea.KeyPgDown, "pgup": tea.KeyPgUp, "home": tea.KeyHome, "end": tea.KeyEnd, "tab": tea.KeyTab, "left": tea.KeyLeft, "right": tea.KeyRight}
	switch {
	case name == "ctrl+c":
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	case name == "ctrl+u":
		return tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl}
	case name == "space":
		return tea.KeyPressMsg{Code: ' ', Text: " "}
	case codes[name] != 0:
		return tea.KeyPressMsg{Code: codes[name]}
	}
	return tea.KeyPressMsg{Code: []rune(name)[0], Text: name}
}

// press sends keys separated by spaces, and returns true if the program ends
func press(m *model, keys string) (quit bool) {
	for _, name := range strings.Fields(keys) {
		_, cmd := m.Update(keyMsg(name))
		quit = drain(m, cmd) || quit
	}
	return quit
}

func screenText(m *model) string { return ansi.Strip(m.View().Content) }

func wantText(t *testing.T, m *model, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(screenText(m), part) {
			t.Errorf("missing %q on the screen:\n%s", part, screenText(m))
		}
	}
}

func wantRan(t *testing.T, b *fakeBackend, want ...string) {
	t.Helper()
	if !slices.Equal(b.ran, want) {
		t.Errorf("commands:\ngot  %q\nwant %q", b.ran, want)
	}
}

func TestKeyNames(t *testing.T) {
	for _, name := range []string{"esc", "enter", "up", "down", "backspace", "pgdown", "pgup", "home", "end", "tab", "left", "right", "ctrl+c", "space", "g"} {
		if got := keyMsg(name).String(); got != name {
			t.Errorf("bubbletea calls the key %q, not %q", got, name)
		}
	}
}

func mark(m *model, id string) bool { return m.page().isMarked(id) }

func TestListShowsUsersWithGroupsAndState(t *testing.T) {
	m := start(newFake(), "dev")
	wantText(t, m, "example.cumulocity.com  t1  adoe", "DEV", "Users 3", "● adoe", "○ clee", "Casey Lee", " operators   readers ")
	if strings.Contains(screenText(m), "device_1") {
		t.Error("device users must not be in the list of users")
	}
	press(m, "tab")
	wantText(t, m, "Device users 1", "device_1")
}

func TestPanelFollowsTheCursor(t *testing.T) {
	m := start(newFake(), "dev")
	wantText(t, m, "╭─ adoe ", "adoe@example.com", "● enabled", "✓ readers", "· admins")
	press(m, "down down")
	wantText(t, m, "╭─ clee ", "○ disabled", "✓ operators")
	press(m, "a")
	wantText(t, m, "╭─ 3 users ", "adoe, bkim, clee", "● 2 enabled ○ 1 disabled", "◐ readers", "2 of 3")
}

func TestSearchAndSelection(t *testing.T) {
	m := start(newFake(), "dev")
	press(m, "/ e x a m p l e enter")
	wantText(t, m, "/ example", "Users 3")
	press(m, "esc / k i m")
	wantText(t, m, "1 of 3")
	// letters are text while the search is typed, also the ones of actions
	press(m, "backspace backspace backspace d i s a b l e d enter")
	if p := m.page(); len(p.shown) != 1 || p.shown[0].ID != "clee" || m.popup != noPopup {
		t.Fatalf("shown %v", p.shown)
	}
	press(m, "space esc")
	wantText(t, m, "1 selected", "✓ ○ clee")
	press(m, "/ k i m enter r")
	if m.working() {
		t.Error("still loading after a reload with a search")
	}
	press(m, "esc")
	press(m, "/ a d o e enter")
	wantText(t, m, "1 selected, 1 not shown")
	press(m, "a")
	if got := m.page().selection(); len(got) != 2 {
		t.Errorf("hidden rows count: %v", got)
	}
	press(m, "a esc esc")
	if len(m.page().marked) != 0 {
		t.Errorf("still selected: %v", m.page().marked)
	}
}

func TestEachListKeepsItsState(t *testing.T) {
	m := start(newFake(), "dev")
	press(m, "/ k i m enter space 4 tab")
	wantText(t, m, "Tenants 3", "t100")
	press(m, "3")
	wantText(t, m, "/ kim", "1 of 3", "1 selected")
}

func TestDisableAsksFirstAndOnlySendsNeededUsers(t *testing.T) {
	b := newFake()
	m := start(b, "dev")
	press(m, "a d")
	wantText(t, m, "Disable 2 users?", "adoe, bkim", "! adoe is the user of this session")
	if strings.Contains(screenText(m), "c8y users") {
		t.Error("the commands are shown without asking")
	}
	press(m, "c")
	wantText(t, m, "c8y users update --id adoe,bkim --enabled=false --force")
	press(m, "c")
	press(m, "space enter") // enter is Cancel at first
	if m.popup != noPopup {
		t.Error("the dialog is still open")
	}
	wantRan(t, b)
	press(m, "d y")
	wantRan(t, b, "users update --id adoe,bkim --enabled=false --force")
	wantText(t, m, "✓ Disabled 2 users", "u to undo", "Users 3")
	if len(m.page().marked) != 0 {
		t.Error("the selection stays after the change")
	}
	press(m, "a d")
	wantText(t, m, "3 users already disabled")
}

func TestButtonsWithTheKeyboard(t *testing.T) {
	b := newFake()
	m := start(b, "dev")
	press(m, "d tab enter")
	wantRan(t, b, "users update --id adoe --enabled=false --force")
}

func TestWorkersAreOnlyUsedForSeveralUsers(t *testing.T) {
	b := newFake()
	m := start(b, "dev")
	m.session.Workers = 5
	press(m, "d y a e y")
	wantRan(t, b, "users update --id adoe --enabled=false --force",
		"users update --id adoe,clee --enabled=true --workers 5 --force")
}

func TestGroups(t *testing.T) {
	b := newFake()
	m := start(b, "dev")
	press(m, "a g")
	wantText(t, m, "· admins", "◐ operators", "1 of 3", "◐ readers", "2 of 3", "type to filter")
	press(m, "space") // operators is first, as somebody is in it
	wantText(t, m, "+ operators", "add 2", "Review 1 change")
	press(m, "down space space")
	wantText(t, m, "− readers", "remove 2")
	press(m, "enter")
	wantText(t, m, "Make these 2 changes?", "+ Add 2 users to operators", "− Remove 2 users from readers", "adoe, bkim", "adoe, clee")
	press(m, "y")
	wantRan(t, b,
		"userreferences addUserToGroup --group operators --user adoe,bkim --force",
		"userreferences deleteUserFromGroup --group readers --user adoe,clee --force")
	wantText(t, m, "✓ Added 2 users to operators, Removed 2 users from readers")
	for _, id := range []string{"adoe", "bkim", "clee"} {
		groups := b.member[id]
		if !slices.Equal(groups, []string{"2"}) {
			t.Errorf("groups of %s: %v", id, groups)
		}
		if !slices.Equal(m.page().member[id], groups) {
			t.Errorf("the screen shows old groups of %s: %v", id, m.page().member[id])
		}
	}
}

func TestToggleGroupReturnsToUnchanged(t *testing.T) {
	m := start(newFake(), "dev")
	press(m, "a g")
	for group, presses := range map[string]int{"1": 2, "2": 3} {
		m.want = map[string]bool{}
		for range presses {
			m.toggleGroup(Group{ID: group})
		}
		if len(m.want) != 0 {
			t.Errorf("group %s after %d times: %v", group, presses, m.want)
		}
	}
	press(m, "enter")
	wantText(t, m, "Nothing to change")
	press(m, "o p e r")
	if g := m.panelGroups(); len(g) != 1 || g[0].Name != "operators" {
		t.Errorf("groups %v", g)
	}
}

func TestChosenGroupsAreNotLostByAccident(t *testing.T) {
	m := start(newFake(), "dev")
	press(m, "g space o p tab")
	wantText(t, m, "First apply the changes")
	m.show(tenantsList)
	if m.list != usersList || len(m.want) != 1 {
		t.Error("the list was changed")
	}
	press(m, "esc")
	if m.groups.filter != "" || len(m.want) != 1 {
		t.Error("the first escape only clears the filter")
	}
	press(m, "esc")
	if len(m.want) != 0 || m.focus != onPanel {
		t.Error("the second escape discards the changes")
	}
	press(m, "esc")
	if m.focus != onList {
		t.Error("the third escape goes back to the list")
	}
}

// The rows of the panel must stay the same, also if the list is loaded again meanwhile
func TestPanelKeepsItsRowsDuringAReload(t *testing.T) {
	b := newFake()
	m := start(b, "dev")
	press(m, "down g down space") // bkim
	b.users = b.users[:1]
	drain(m, m.page().load())
	press(m, "enter")
	if rows := m.proposed.commands[0].Rows; len(rows) != 1 || rows[0].ID != "bkim" {
		t.Errorf("rows %v", rows)
	}
}

func TestEscapeAndCtrlCNeverChange(t *testing.T) {
	for _, keys := range []string{"d esc", "d n", "d enter", "a g space esc esc", "a g space enter esc esc esc", "a d ctrl+c", "a g space ctrl+c", "ctrl+c", "q"} {
		b := newFake()
		m := start(b, "dev")
		quit := press(m, keys)
		if want := strings.HasSuffix(keys, "ctrl+c") || keys == "q"; quit != want {
			t.Errorf("%s: quit %v", keys, quit)
		}
		wantRan(t, b)
	}
}

func TestPasteIsNotReadAsKeys(t *testing.T) {
	b := newFake()
	m := start(b, "dev")
	m.Update(tea.PasteMsg{Content: "ady"})
	if m.popup != noPopup || len(m.page().marked) != 0 {
		t.Error("the paste was read as keys")
	}
	press(m, "/")
	m.Update(tea.PasteMsg{Content: "bk\nim"})
	if len(m.page().shown) != 1 {
		t.Errorf("search %q", m.page().search)
	}
}

func TestReadOnlySession(t *testing.T) {
	for _, mode := range []string{"prod", "", "other"} {
		b := newFake()
		m := start(b, mode)
		wantText(t, m, "read-only")
		press(m, "a d")
		wantText(t, m, "Read-only session")
		press(m, "e y enter esc")
		press(m, "g space")
		wantText(t, m, "Read-only session", "· admins")
		press(m, "enter y")
		wantRan(t, b)
	}
}

func TestQualCanNotRemove(t *testing.T) {
	b := newFake()
	m := start(b, "qual")
	press(m, "g space")
	wantText(t, m, "Mode qual does not allow removing groups", "✓ readers")
	press(m, "o p e r space enter y")
	wantRan(t, b, "userreferences addUserToGroup --group operators --user adoe --force")
	press(m, "u")
	wantText(t, m, "Mode qual does not allow removing groups")
}

func TestFailuresAreShownAndCanBeRepeated(t *testing.T) {
	b := newFake()
	b.broken["bkim"] = true
	m := start(b, "dev")
	press(m, "a d y")
	wantText(t, m, "✕ Not everything was changed: Disable 2 users", "c for details")
	press(m, "c")
	wantText(t, m, "✕ Disable 2 users", "Not changed: bkim", "bkim is broken", "r try again")
	b.broken = nil
	press(m, "r")
	wantText(t, m, "Disable 1 user?")
	press(m, "esc")
	if m.popup != changesPopup {
		t.Error("escape goes back to the changes")
	}
	press(m, "r y")
	wantText(t, m, "✓ Disabled 1 user")
	press(m, "c r")
	wantText(t, m, "Nothing to try again")
}

func TestFailedReloadIsNotReportedAsDone(t *testing.T) {
	b := newFake()
	m := start(b, "dev")
	press(m, "d")
	b.readErr = errors.New("no network")
	press(m, "y")
	wantText(t, m, "Not everything was changed")
	press(m, "c")
	wantText(t, m, "The result was not checked: no network")
}

func TestDryRun(t *testing.T) {
	b := newFake()
	m := start(b, "dev")
	m.session.Dry = true
	wantText(t, m, "DRY RUN")
	press(m, "d")
	wantText(t, m, "(dry run)")
	press(m, "y")
	wantText(t, m, "Dry run, nothing was changed")
	press(m, "u")
	wantText(t, m, "Nothing to undo")
}

func TestUndo(t *testing.T) {
	b := newFake()
	m := start(b, "dev")
	before := fmt.Sprint(b.users, b.member)
	press(m, "u")
	wantText(t, m, "Nothing to undo")
	// two changes, taken back one after the other
	press(m, "a g space down space space enter y")
	press(m, "a d y")
	b.ran = nil
	press(m, "u")
	wantText(t, m, "Undo: enable 2 users?", "adoe, bkim")
	wantRan(t, b)
	press(m, "y u")
	wantText(t, m, "Undo: make these 2 changes?", "+ Add 2 users to readers", "− Remove 2 users from operators")
	press(m, "y u")
	wantText(t, m, "Nothing to undo")
	for id := range b.member {
		slices.Sort(b.member[id])
	}
	if after := fmt.Sprint(b.users, b.member); after != before {
		t.Errorf("after undo:\n%s\nbefore:\n%s", after, before)
	}
}

// Only what was really changed is taken back
func TestUndoAfterAFailure(t *testing.T) {
	b := newFake()
	b.broken["bkim"] = true
	m := start(b, "dev")
	press(m, "a d y")
	b.ran, b.broken = nil, nil
	press(m, "u y")
	wantRan(t, b, "users update --id adoe --enabled=true --force")
}

func TestCommandsWhichWereRun(t *testing.T) {
	m := start(newFake(), "dev")
	press(m, "c")
	wantText(t, m, "Nothing was changed yet")
	press(m, "esc d y c")
	if strings.Contains(screenText(m), "c8y users") || len(m.exitReport()) != 0 {
		t.Error("the commands are shown without asking")
	}
	press(m, "c")
	wantText(t, m, "✓ Disable 1 user", "c8y users update --id adoe --enabled=false --force")
	if got := strings.Join(m.exitReport(), "\n"); !strings.Contains(got, "c8y users update --id adoe") {
		t.Errorf("after the screen: %q", got)
	}
}

// send presses a key without running its commands
func send(m *model, name string) tea.Cmd { _, cmd := m.Update(keyMsg(name)); return cmd }

func TestTheListCanBeUsedWhileAChangeRuns(t *testing.T) {
	b := newFake()
	m := start(b, "dev")
	press(m, "d")
	first := send(m, "y")
	wantText(t, m, "Disable 1 user", "⠋ adoe")
	press(m, "d")
	wantText(t, m, "still being changed")
	press(m, "g space")
	wantText(t, m, "still being changed")
	press(m, "esc down d y") // another user: waits for the first
	wantRan(t, b)
	wantText(t, m, "1 more waiting", "⠋ bkim")
	drain(m, first)
	wantRan(t, b, "users update --id adoe --enabled=false --force", "users update --id bkim --enabled=false --force")
	wantText(t, m, "✓ Disabled 1 user", "○ adoe", "○ bkim")
}

func TestStopRunsNoFurtherCommand(t *testing.T) {
	b := newFake()
	m := start(b, "dev")
	press(m, "g down space down space enter")
	cmd := send(m, "y")
	press(m, "c x esc") // while the first command runs
	drain(m, cmd)
	wantRan(t, b, "userreferences addUserToGroup --group admins --user adoe --force")
	wantText(t, m, "Stopped")
	press(m, "c")
	wantText(t, m, "✓ Add 1 user to admins", "✕ Add 1 user to operators  not started")
}

func TestQuitWaitsForTheCommandWhichRuns(t *testing.T) {
	b := newFake()
	m := start(b, "dev")
	press(m, "g down space down space enter")
	cmd := send(m, "y")
	if press(m, "q") {
		t.Fatal("left while a command runs")
	}
	wantText(t, m, "Finishing the current change")
	press(m, "d y")
	if !drain(m, cmd) {
		t.Fatal("did not leave after the command")
	}
	wantRan(t, b, "userreferences addUserToGroup --group admins --user adoe --force")
	if got, want := m.exitReport(), []string{"Not checked: Add 1 user to admins", "Not started: Add 1 user to operators"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	m = start(newFake(), "dev")
	press(m, "d")
	send(m, "y")
	send(m, "ctrl+c")
	if !press(m, "ctrl+c") {
		t.Error("the second ctrl+c does not leave")
	}
}

func TestOnlyVisibleRowsAreRead(t *testing.T) {
	b := newFake()
	b.users = nil
	for i := range 1000 {
		name := fmt.Sprintf("user%04d", i)
		b.users = append(b.users, Row{ID: name, Title: name, On: true})
	}
	m := start(b, "dev")
	if limit := 2 * m.listRows(); b.reads != limit {
		t.Errorf("%d reads, want %d", b.reads, limit)
	}
	press(m, "end")
	wantText(t, m, "● user0999")
	press(m, "home")
	wantText(t, m, "● user0000")
	press(m, "a")
	if b.reads > 5*m.listRows() {
		t.Errorf("%d reads for a selection", b.reads)
	}
	wantText(t, m, "Press g to load them for 1000 users")
	press(m, "g space")
	if m.want["1"] != true || b.reads != 1000 {
		t.Errorf("want %v after %d reads", m.want, b.reads)
	}
}

// clickOn clicks on the first place with this text, dx cells to the right
func clickOn(t *testing.T, m *model, text string, dx int) {
	t.Helper()
	for y, line := range strings.Split(screenText(m), "\n") {
		if before, _, ok := strings.Cut(line, text); ok {
			_, cmd := m.Update(tea.MouseClickMsg{X: ansi.StringWidth(before) + dx, Y: y, Button: tea.MouseLeft})
			drain(m, cmd)
			_, cmd = m.Update(tea.MouseReleaseMsg{X: ansi.StringWidth(before) + dx, Y: y, Button: tea.MouseLeft})
			drain(m, cmd)
			return
		}
	}
	t.Errorf("no %q on the screen:\n%s", text, screenText(m))
}

func TestMouse(t *testing.T) {
	b := newFake()
	m := start(b, "dev")
	clickOn(t, m, "● bkim", 3)
	wantText(t, m, "╭─ bkim ")
	clickOn(t, m, "○ clee", -2) // the column of the selection
	if !mark(m, "clee") {
		t.Error("clee is not selected")
	}
	clickOn(t, m, "· admins", 0)
	wantText(t, m, "+ admins")
	clickOn(t, m, "● adoe", 0)
	wantText(t, m, "First apply the changes", "+ admins")
	clickOn(t, m, "Review 1 change", 0)
	clickOn(t, m, "Cancel esc", 0)
	wantRan(t, b)
	clickOn(t, m, "Review 1 change", 0)
	clickOn(t, m, "○ clee", 0) // behind the dialog
	clickOn(t, m, "Apply y", 0)
	wantRan(t, b, "userreferences addUserToGroup --group admins --user clee --force")
	clickOn(t, m, "u undo", 0)
	wantText(t, m, "Undo: remove 1 user from admins?")
	press(m, "esc")
	clickOn(t, m, "Tenant ", 0)
	clickOn(t, m, "Tenants", 0)
	wantText(t, m, "t100")
	clickOn(t, m, "f filter", 0)
	clickOn(t, m, "▌ cockpit", 4)
	wantText(t, m, "application cockpit ✕", "2 of 3")
	clickOn(t, m, "cockpit ✕", 8)
	wantText(t, m, "Tenants 3")
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.page().cursor != 2 {
		t.Errorf("cursor %d after the wheel", m.page().cursor)
	}
}

func TestEveryScreenFitsTheTerminal(t *testing.T) {
	b := newFake()
	b.docs = sampleDocs()
	b.operations = map[string]string{"op101": `{"status":"SUCCESSFUL","c8y_Command":{"result":"a very long line of output which does not fit on small screens 漢字\n\tb"}}`, "op102": `{"status":"FAILED"}`, "op103": `{"status":"FAILED"}`}
	for i := range 60 {
		name := fmt.Sprintf("a-long-user-name-%d@example.com", i)
		b.users = append(b.users, Row{ID: name, Title: name, Name: "Ünï 漢字 Name", On: true})
		b.groups = append(b.groups, Group{ID: fmt.Sprint(100 + i), Name: fmt.Sprintf("group %d", i)})
	}
	for _, size := range [][2]int{{80, 24}, {40, 10}, {20, 5}, {5, 2}, {96, 20}, {200, 50}} {
		m := start(b, "dev")
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		for _, keys := range []string{"?", "down", "esc", "f", "esc", "a", "/ g r o", "esc", "a", "end", "g", "down down space down space", "enter", "down down down", "c", "y", "c", "c", "esc", "a", "d", "c", "esc", "u", "esc", "n", "enter", "x", "enter", "esc", "4", "tab", "1", "a", "o", "down", "esc", "s", "l s", "enter", "y", "esc", "esc", "enter", "tab", "enter", "esc", "tab", "tab", "down", "tab", "tab", "tab", "esc", "x", "esc", ":", "a l", "enter", "x", "l", "esc", "f", "down space", "enter", "tab", "tab", "n", "esc", "1", "D", "enter", "esc", "tab", "v", "enter", "- z z", "/ x y", "esc", "/ n a", "enter", "esc"} {
			press(m, keys)
			lines := strings.Split(screenText(m), "\n")
			if len(lines) > size[1] {
				t.Errorf("%v %q: %d lines", size, keys, len(lines))
			}
			for _, line := range lines {
				if ansi.StringWidth(line) > size[0] {
					t.Errorf("%v %q: line is too wide: %q", size, keys, line)
				}
			}
		}
	}
}

func TestOnlyOneGroup(t *testing.T) {
	b := newFake()
	m := start(b, "dev")
	press(m, "f")
	wantText(t, m, "Show users in one group", "operators")
	press(m, "r e a d enter")
	wantText(t, m, "2 of 3", "group readers ✕", "adoe", "clee")
	press(m, "/ c l e e enter")
	wantText(t, m, "1 of 3")
	press(m, "esc") // the text first, then the group
	wantText(t, m, "2 of 3", "group readers ✕")
	// a user who leaves the group is not shown any more
	press(m, "home g r e a d space enter y")
	wantRan(t, b, "userreferences deleteUserFromGroup --group readers --user adoe --force")
	wantText(t, m, "1 of 3", "Removed 1 user from readers")
	press(m, "esc")
	wantText(t, m, "Users 3")
	if strings.Contains(screenText(m), "group readers") {
		t.Error("the group is still shown")
	}
	b.onlyErr = errors.New("no access")
	press(m, "f enter")
	wantText(t, m, "Could not load the users of admins: no access", "Users 3")
}

func TestTenants(t *testing.T) {
	b := newFake()
	m := start(b, "dev")
	m.session.Tenant = "t100"
	m.Update(tea.WindowSizeMsg{Width: 170, Height: 24})
	drain(m, m.show(tenantsList))
	wantText(t, m, "Tenants 3", "Company", "Applications", "Beta Works", "○ t200", " cockpit  +1")
	press(m, "a g")
	wantText(t, m, "╭─ 3 tenants", "◐ cockpit", "2 of 3")
	press(m, "space down space enter") // the first of two applications with the same name
	wantText(t, m, "+ Subscribe 1 tenant to cockpit", "+ Subscribe 3 tenants to oee (11)")
	press(m, "c")
	wantText(t, m, "--tenant t200 --application cockpit", `printf '%s\n' t100 t200 t300 | c8y tenants applications enable --tenant - --application 11`)
	press(m, "y")
	wantRan(t, b, "tenants applications enable --tenant t200 --application cockpit --force",
		"tenants applications enable --tenant - --application 11 --force < t100 t200 t300")
	wantText(t, m, "✓ Subscribed 1 tenant to cockpit, Subscribed 3 tenants to oee (11)")
	b.ran = nil
	press(m, "g space enter")
	wantText(t, m, "! t100 is the tenant of this session")
	press(m, "y")
	wantRan(t, b, "tenants applications disable --tenant t100 --application cockpit --force")
	press(m, "f enter")
	wantText(t, m, "2 of 3", "application cockpit ✕")
}

// With SNAPSHOTS=<folder> the screens are written as files with colors
func TestSnapshots(t *testing.T) {
	folder := os.Getenv("SNAPSHOTS")
	if folder == "" {
		t.Skip("SNAPSHOTS is not set")
	}
	b := newFake()
	b.groups = nil
	for i, name := range []string{"admins", "business", "devices", "maintenance", "operators", "readers", "Shift leads"} {
		b.groups = append(b.groups, Group{ID: fmt.Sprint(i + 1), Name: name})
	}
	first := strings.Fields("Alex Bo Casey Dana Eli Finn Gray Harper Indy Jules Kai Lee Max Noa Ona Pat Quinn Robin Sam Toni")
	last := strings.Fields("Archer Baker Carter Dyer Ellis Fisher Gardner Hunter Ives Jensen Kim Lopez Mason")
	b.users = nil
	for i := range 203 {
		f, l := first[i%20], last[(i*7+i/20)%13]
		id := strings.ToLower(f + "." + l)
		if i >= 100 {
			id += fmt.Sprint(i)
		}
		b.users = append(b.users, Row{ID: id, Title: id, Name: f + " " + l, Extra: id + "@example.com", On: i%17 != 5})
		for g := range 7 {
			if g != 2 && (i+g)%(g+2) == 0 {
				b.member[id] = append(b.member[id], fmt.Sprint(g+1))
			}
		}
	}
	slices.SortFunc(b.users, func(a, b Row) int { return strings.Compare(a.ID, b.ID) })
	m := start(b, "dev")
	m.session.User, m.session.Tenant = "admin", "t12345"
	resize := func(width, height int) {
		_, cmd := m.Update(tea.WindowSizeMsg{Width: width, Height: height})
		drain(m, cmd)
	}
	resize(118, 30)
	snap := func(name string) {
		if err := os.WriteFile(folder+"/"+name+".ansi", []byte(m.View().Content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	snap("1-list")
	press(m, "/ d y e r")
	snap("2-search")
	press(m, "enter space space g m a i n space ctrl+u")
	press(m, "esc down space")
	snap("3-groups")
	press(m, "enter")
	snap("4-confirm")
	press(m, "c")
	snap("5-commands")
	cmd := send(m, "y")
	snap("6-running")
	drain(m, cmd)
	snap("7-done")
	press(m, "esc f")
	snap("8-pick")
	press(m, "esc ?")
	snap("9-help")
	press(m, "esc")
	b.broken["alex.ellis"] = true
	press(m, "a d y c")
	snap("10-failed")
	press(m, "esc")
	resize(80, 24)
	snap("11-narrow")
	resize(118, 30)
	m.theme = newTheme(false)
	press(m, "/ k i m enter space space g space")
	snap("12-light")
	b.docs = sampleDocs()
	at := time.Now().Add(-7 * time.Minute)
	b.activity = Activity{Alarms: []Item{{ID: "1", Title: "Pressure is above the limit", Severity: "CRITICAL", Status: "ACTIVE", Time: at}},
		Operations: []Item{{ID: "2", Title: "$ df -h", Status: "SUCCESSFUL", Time: at}, {ID: "3", Title: "Restart device", Status: "EXECUTING", Time: at}}}
	press(m, "ctrl+u esc esc 1")
	snap("13-light-devices")
	press(m, "down enter")
	snap("14-light-page")
	m.theme = newTheme(true)
	press(m, "esc o")
	snap("15-operation")
	resize(80, 24)
	press(m, "esc")
	snap("16-narrow")
	press(m, "enter")
	snap("17-narrow-page")
	press(m, "8 / s e r")
	snap("18-narrow-json")
	resize(118, 30)
	m.theme = newTheme(false)
	press(m, "esc down down")
	snap("19-light-json")
	press(m, "esc esc")
	b.lists = map[list]map[string]string{alarmsList: {}}
	for _, doc := range alarmDocs(60) {
		b.lists[alarmsList][gjson.Get(doc, "id").String()] = doc
	}
	b.lists[alarmsList]["1003"], _ = sjson.Set(b.lists[alarmsList]["1003"], "status", "ACKNOWLEDGED")
	press(m, ": a l a r m s enter")
	snap("30-light-alarms")
	press(m, "f")
	snap("31-light-filter")
	m.theme = newTheme(true)
	press(m, "esc a")
	snap("32-alarms-selected")
	press(m, "x")
	snap("33-alarm-actions")
	press(m, "esc ?")
	snap("34-help")
	press(m, "esc D")
	snap("35-delete-typed")
	press(m, "esc l")
	cmd = send(m, "y")
	snap("36-progress")
	drain(m, cmd)
	resize(80, 24)
	press(m, "esc esc")
	snap("37-narrow-alarms")
	resize(80, 14)
	snap("38-small-alarms")
}

func TestCommandText(t *testing.T) {
	for _, tc := range []struct {
		cmd  Command
		want string
	}{
		{Command{Kind: enableUser, Rows: []Row{{ID: "a b,c"}, {ID: "it's"}}},
			`c8y users update --id '"a b,c",it'\''s' --enabled=true --force`},
		{Command{Kind: addToGroup, Group: Group{ID: "12", Name: "Shift leads"}, Rows: []Row{{ID: "x@example.com"}}},
			"c8y userreferences addUserToGroup --group 'Shift leads' --user x@example.com --force"},
	} {
		if got := tc.cmd.String(); got != tc.want {
			t.Errorf("got  %s\nwant %s", got, tc.want)
		}
	}
	// names which c8y could read as an id, a wildcard, a list or a reference
	for _, name := range []string{"123", "a*", "a,b", "id:5", "", " a", "-a"} {
		if got := groupRef(Group{ID: "12", Name: name}); got != "12" {
			t.Errorf("group %q is sent as %q", name, got)
		}
	}
}

func TestTextOfTheTenantCanNotControlTheTerminal(t *testing.T) {
	if got := clean("a\x1b[2Jb\x07\r\nc\u202e"); got != "ab c" {
		t.Errorf("%q", got)
	}
}

func TestWrap(t *testing.T) {
	got := wrap("c8y users update --id adoe,bkim --force", 25)
	if want := []string{"c8y users update --id", "adoe,bkim --force"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	got = wrap("--id aaaaaaaaaaaaaaaaaaaaaaaaa,b", 10)
	if want := []string{"--id", "aaaaaaaaaa", "aaaaaaaaaa", "aaaaa,b"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

func TestErrorMessages(t *testing.T) {
	log := "2026-12-28T20:23:07.415+0100\tERROR\tserverError: Not found PUT http://x/user/t1/users/nobody: 404\n\nError Response\n\n{\n}\n"
	if got := errorMessages(log); len(got) != 1 || got[0] != "Not found PUT http://x/user/t1/users/nobody: 404" {
		t.Errorf("%q", got)
	}
}
