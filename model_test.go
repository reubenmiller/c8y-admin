package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// fakeBackend is a tenant in memory, which understands the commands of plan.go
type fakeBackend struct {
	users   []User
	groups  []Group
	member  map[string][]string
	broken  map[string]bool // users which can't be changed
	ran     []string
	reads   int
	readErr error
}

func (b *fakeBackend) Users(devices bool) ([]User, error) {
	if b.readErr != nil {
		return nil, b.readErr
	}
	return slices.DeleteFunc(slices.Clone(b.users), func(u User) bool {
		return strings.HasPrefix(u.UserName, devicePrefix) != devices
	}), nil
}
func (b *fakeBackend) Groups() ([]Group, error) { return b.groups, nil }
func (b *fakeBackend) UserGroups(id string) ([]string, error) {
	b.reads++
	return slices.Clone(b.member[id]), nil
}
func (b *fakeBackend) Run(args []string) error {
	b.ran = append(b.ran, strings.Join(args, " "))
	flag := func(name string) string {
		if i := slices.Index(args, name); i >= 0 {
			return args[i+1]
		}
		return ""
	}
	var failed []string
	for _, id := range strings.Split(flag("--id")+flag("--user"), ",") {
		if b.broken[id] {
			failed = append(failed, id+" is broken")
			continue
		}
		for i := range b.users {
			if b.users[i].ID == id && args[1] == "update" {
				b.users[i].Enabled = slices.Contains(args, "--enabled=true")
			}
		}
		for _, g := range b.groups {
			if g.Name != flag("--group") {
				continue
			}
			b.member[id] = slices.DeleteFunc(b.member[id], func(s string) bool { return s == g.ID })
			if args[1] == "addUserToGroup" {
				b.member[id] = append(b.member[id], g.ID)
			}
		}
	}
	if len(failed) > 0 {
		return &commandError{messages: failed, err: errors.New("exit status 4")}
	}
	return nil
}

func newFake() *fakeBackend {
	b := &fakeBackend{
		groups: []Group{{"1", "admins"}, {"2", "operators"}, {"3", "readers"}},
		member: map[string][]string{"adoe": {"3"}, "bkim": {}, "clee": {"2", "3"}},
		broken: map[string]bool{},
		users: []User{
			{"adoe", "adoe", "Alex Doe", "adoe@example.com", true},
			{"bkim", "bkim", "Bo Kim", "bkim@example.com", true},
			{"clee", "clee", "Casey Lee", "clee@example.com", false},
			{"device_1", "device_1", "", "", true},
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
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	drain(m, m.Init())
	return m
}

func keyMsg(name string) tea.KeyPressMsg {
	codes := map[string]rune{"esc": tea.KeyEscape, "enter": tea.KeyEnter, "up": tea.KeyUp, "down": tea.KeyDown,
		"backspace": tea.KeyBackspace, "pgdown": tea.KeyPgDown, "pgup": tea.KeyPgUp, "home": tea.KeyHome, "end": tea.KeyEnd}
	switch {
	case name == "ctrl+c":
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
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
	for _, name := range []string{"esc", "enter", "up", "down", "backspace", "pgdown", "pgup", "home", "end", "ctrl+c", "space", "g"} {
		if got := keyMsg(name).String(); got != name {
			t.Errorf("bubbletea calls the key %q, not %q", got, name)
		}
	}
}

func TestListShowsUsersWithGroupsAndState(t *testing.T) {
	m := start(newFake(), "dev")
	wantText(t, m, "t1  example.cumulocity.com", "mode: dev", "Users  3 of 3", "adoe", "Casey Lee", "disabled", "operators, readers")
	if strings.Contains(screenText(m), "device_1") {
		t.Error("device users must not be in the list of users")
	}
	press(m, "u")
	wantText(t, m, "Device users  1 of 1", "device_1")
}

func TestFilterAndMarks(t *testing.T) {
	m := start(newFake(), "dev")
	press(m, "/ e x a m p l e enter")
	wantText(t, m, "3 of 3", "filter: example")
	press(m, "esc / k i m")
	wantText(t, m, "1 of 3")
	// letters are text while the filter is typed, also the ones of actions
	press(m, "backspace backspace backspace d i s a b l e d enter")
	if len(m.shown) != 1 || m.shown[0].ID != "clee" || m.screen != listScreen {
		t.Fatalf("shown %v", m.shown)
	}
	press(m, "space esc")
	wantText(t, m, "1 marked", "[x] clee")
	press(m, "/ a d o e enter")
	wantText(t, m, "1 marked (1 hidden by the filter)")
	press(m, "a")
	if got := m.selection(); len(got) != 2 {
		t.Errorf("hidden marks count: %v", got)
	}
	press(m, "a esc esc")
	if len(m.marked) != 0 {
		t.Errorf("marks left: %v", m.marked)
	}
}

func TestDisableAsksFirstAndOnlySendsNeededUsers(t *testing.T) {
	b := newFake()
	m := start(b, "dev")
	press(m, "a d")
	wantText(t, m, "Run 1 command?", "disable: 2 users", "c8y users update --id adoe,bkim --enabled=false --force", "Careful: adoe is the user of this session")
	wantRan(t, b)
	press(m, "enter space")
	wantRan(t, b)
	press(m, "y")
	wantRan(t, b, "users update --id adoe,bkim --enabled=false --force")
	wantText(t, m, "done: disable (2 users)", "Users  3 of 3")
	if len(m.marked) != 0 {
		t.Error("the marks stay after success")
	}
	press(m, "a d")
	wantText(t, m, "3 users already disabled")
}

func TestWorkersAreOnlyUsedForSeveralUsers(t *testing.T) {
	b := newFake()
	m := start(b, "dev")
	m.session.Workers = 5
	press(m, "d y a e y")
	wantRan(t, b, "users update --id adoe --enabled=false --force",
		"users update --id adoe,clee --enabled=true --workers 5 --force")
}

func TestWithoutMarkTheUserAtTheCursorIsUsed(t *testing.T) {
	b := newFake()
	m := start(b, "dev")
	press(m, "down down e y")
	wantRan(t, b, "users update --id clee --enabled=true --force")
}

func TestGroups(t *testing.T) {
	b := newFake()
	m := start(b, "dev")
	press(m, "a g")
	wantText(t, m, "Groups for adoe, bkim, clee", "[ ] admins", "[-] operators  1 of 3", "[-] readers    2 of 3")
	press(m, "down space")
	wantText(t, m, "[x] operators  add 2")
	press(m, "down space space")
	wantText(t, m, "[ ] readers    remove 2")
	press(m, "enter")
	wantText(t, m, "Run 2 commands?", "add to operators: 2 users", "remove from readers: 2 users")
	press(m, "y")
	wantRan(t, b,
		"userreferences addUserToGroup --group operators --user adoe,bkim --force",
		"userreferences deleteUserFromGroup --group readers --user adoe,clee --force")
	wantText(t, m, "done: add to operators (2 users), remove from readers (2 users)")
	for id, groups := range b.member {
		if !slices.Equal(groups, []string{"2"}) {
			t.Errorf("groups of %s: %v", id, groups)
		}
		if !slices.Equal(m.member[id], groups) {
			t.Errorf("the screen shows old groups of %s: %v", id, m.member[id])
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
	wantText(t, m, "nothing to change")
	// typing filters the groups
	press(m, "o p e r")
	if g := m.shownGroups(); len(g) != 1 || g[0].Name != "operators" {
		t.Errorf("groups %v", g)
	}
}

func TestEscapeAndCtrlCNeverChange(t *testing.T) {
	for _, keys := range []string{"d esc", "d n", "a g space esc", "a g space enter esc esc", "a d ctrl+c", "a g space ctrl+c", "ctrl+c", "q"} {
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
	if m.screen != listScreen || len(m.marked) != 0 {
		t.Error("the paste was read as keys")
	}
	press(m, "/")
	m.Update(tea.PasteMsg{Content: "bk\nim"})
	if len(m.shown) != 1 {
		t.Errorf("filter %q", m.filter)
	}
}

func TestReadOnlySession(t *testing.T) {
	for _, mode := range []string{"prod", "", "other"} {
		b := newFake()
		m := start(b, mode)
		wantText(t, m, "(read-only)")
		press(m, "a d")
		wantText(t, m, "read-only session")
		press(m, "e y enter")
		press(m, "g space")
		wantText(t, m, "read-only session", "[ ] admins")
		press(m, "enter y")
		wantRan(t, b)
	}
}

func TestQualCanNotRemove(t *testing.T) {
	b := newFake()
	m := start(b, "qual")
	press(m, "g down down space")
	wantText(t, m, "mode qual does not allow removing", "[x] readers")
	press(m, "up space enter y")
	wantRan(t, b, "userreferences addUserToGroup --group operators --user adoe --force")
}

func TestFailuresAreShownAndStayMarked(t *testing.T) {
	b := newFake()
	b.broken["bkim"] = true
	m := start(b, "dev")
	press(m, "a d y")
	wantText(t, m, "Not everything was changed", "not done: disable for 1 user", "bkim is broken")
	press(m, "esc")
	wantText(t, m, "1 marked", "[x] bkim")
	b.broken = nil
	press(m, "d y")
	wantText(t, m, "done: disable (1 user)")
}

func TestFailedReloadIsNotReportedAsDone(t *testing.T) {
	b := newFake()
	m := start(b, "dev")
	press(m, "d")
	b.readErr = errors.New("no network")
	press(m, "y")
	wantText(t, m, "the result was not checked", "no network")
}

func TestDryRun(t *testing.T) {
	b := newFake()
	m := start(b, "dev")
	m.session.Dry = true
	wantText(t, m, "DRY RUN")
	press(m, "d y")
	wantText(t, m, "dry run, nothing was changed")
}

func TestStopRunsNoFurtherCommand(t *testing.T) {
	b := newFake()
	m := start(b, "dev")
	press(m, "g space down space enter")
	_, cmd := m.Update(keyMsg("y"))
	m.Update(keyMsg("esc")) // while the first command runs
	drain(m, cmd)
	wantRan(t, b, "userreferences addUserToGroup --group admins --user adoe --force")
	wantText(t, m, "stopped: 1 command not run", "not done: add to operators")
}

func TestOnlyVisibleRowsAreRead(t *testing.T) {
	b := newFake()
	b.users = nil
	for i := range 1000 {
		name := fmt.Sprintf("user%04d", i)
		b.users = append(b.users, User{ID: name, UserName: name, Enabled: true})
	}
	m := start(b, "dev")
	if limit := 2 * m.rows(); b.reads != limit {
		t.Errorf("%d reads, want %d", b.reads, limit)
	}
	press(m, "end")
	wantText(t, m, ">[ ] user0999")
	press(m, "home")
	wantText(t, m, ">[ ] user0000")
}

func TestEveryScreenFitsTheTerminal(t *testing.T) {
	b := newFake()
	for i := range 60 {
		name := fmt.Sprintf("a-long-user-name-%d@example.com", i)
		b.users = append(b.users, User{ID: name, UserName: name, Name: "Ünï 漢字 Name", Enabled: true})
		b.groups = append(b.groups, Group{ID: fmt.Sprint(100 + i), Name: fmt.Sprintf("group %d", i)})
	}
	for _, size := range [][2]int{{80, 24}, {40, 10}, {20, 5}, {200, 50}} {
		m := start(b, "dev")
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		for _, keys := range []string{"a", "end", "g", "up space down down", "enter", "down down down", "esc esc", "d"} {
			press(m, keys)
			lines := strings.Split(screenText(m), "\n")
			if len(lines) > max(size[1], frameLines+1) {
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

func TestCommandText(t *testing.T) {
	for _, tc := range []struct {
		cmd  Command
		want string
	}{
		{Command{Kind: enableUser, Users: []User{{ID: "a b,c"}, {ID: "it's"}}},
			`c8y users update --id '"a b,c",it'\''s' --enabled=true --force`},
		{Command{Kind: addToGroup, Group: Group{"12", "Shift leads"}, Users: []User{{ID: "x@example.com"}}},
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
	if got := clean("a\x1b[2Jb\x07\r\nc\u202e"); got != "abc" {
		t.Errorf("%q", got)
	}
}

func TestErrorMessages(t *testing.T) {
	log := "2026-12-28T20:23:07.415+0100\tERROR\tserverError: Not found PUT http://x/user/t1/users/nobody: 404\n\nError Response\n\n{\n}\n"
	if got := errorMessages(log); len(got) != 1 || got[0] != "Not found PUT http://x/user/t1/users/nobody: 404" {
		t.Errorf("%q", got)
	}
}
