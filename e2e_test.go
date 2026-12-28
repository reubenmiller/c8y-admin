//go:build !windows

package main

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"charm.land/cvt"
	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"
)

// The tests in this file run the real "c8y admin" in a pseudo-terminal against the fake server.
// Run them with ./test-e2e.sh, which sets C8Y_ADMIN_E2E and the session

const waitTime = 8 * time.Second

type terminal struct {
	t      *testing.T
	pty    *os.File
	screen *cvt.SafeEmulator
	cmd    *exec.Cmd
	exited chan error
}

func openAdmin(t *testing.T, env string, args ...string) *terminal {
	t.Helper()
	cmd := exec.Command("c8y", args...)
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", env)
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 24, Cols: 110})
	if err != nil {
		t.Fatal(err)
	}
	term := &terminal{t: t, pty: f, screen: cvt.NewSafeEmulator(110, 24), cmd: cmd, exited: make(chan error, 1)}
	go func() {
		_, _ = io.Copy(term.screen, f)
		term.exited <- cmd.Wait()
	}()
	go func() { _, _ = io.Copy(f, term.screen) }() // answers of the terminal to queries
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = f.Close()
	})
	return term
}

// parallel: each test changes other users, and none depends on the number of all users
func parallel(t *testing.T) {
	if os.Getenv("C8Y_ADMIN_E2E") == "" {
		t.Skip("run ./test-e2e.sh")
	}
	t.Parallel()
}

func (term *terminal) text() string {
	lines := strings.Split(ansi.Strip(term.screen.Render()), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \r")
	}
	return strings.Join(lines, "\n")
}

func (term *terminal) send(keys string) {
	term.t.Helper()
	if _, err := term.pty.WriteString(keys); err != nil {
		term.t.Fatal(err)
	}
}

// esc needs a pause: a terminal sends Alt+x as escape and x at once
func (term *terminal) esc() {
	term.t.Helper()
	term.send("\x1b")
	time.Sleep(200 * time.Millisecond)
}

// wait waits for all parts on the screen, and returns the time it took
func (term *terminal) wait(parts ...string) time.Duration {
	term.t.Helper()
	start := time.Now()
	for time.Since(start) < waitTime {
		text := term.text()
		if !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(text, p) }) {
			return time.Since(start)
		}
		time.Sleep(5 * time.Millisecond)
	}
	term.t.Fatalf("missing %q on the screen:\n%s", parts, term.text())
	return 0
}

// waitGone waits until a text is not on the screen any more
func (term *terminal) waitGone(part string) time.Duration {
	term.t.Helper()
	start := time.Now()
	for time.Since(start) < waitTime {
		if !strings.Contains(term.text(), part) {
			return time.Since(start)
		}
		time.Sleep(5 * time.Millisecond)
	}
	term.t.Fatalf("still %q on the screen:\n%s", part, term.text())
	return 0
}

func (term *terminal) waitExit() {
	term.t.Helper()
	select {
	case err := <-term.exited:
		if err != nil {
			term.t.Fatalf("exit: %v\n%s", err, term.text())
		}
	case <-time.After(waitTime):
		term.t.Fatalf("still running:\n%s", term.text())
	}
}

// snap shows the screen in the log of the test
func (term *terminal) snap(name string) {
	term.t.Helper()
	term.t.Logf("%s\n%s", name, term.text())
}

func c8y(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("c8y", args...).Output()
	if err != nil {
		t.Fatalf("c8y %v: %v", args, err)
	}
	return string(out)
}

func enabled(t *testing.T, user string) bool {
	t.Helper()
	var doc struct{ Enabled bool }
	if err := json.Unmarshal([]byte(c8y(t, "users", "get", "--id", user, "-o", "json")), &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Enabled
}

func groupsOf(t *testing.T, user string) []string {
	t.Helper()
	var list []string
	for _, line := range strings.Fields(c8y(t, "users", "listUserMembership", "--id", user, "--pageSize", "100", "--select", "id", "-o", "csv")) {
		list = append(list, line)
	}
	slices.Sort(list)
	return list
}

func groupID(t *testing.T, name string) string {
	t.Helper()
	return strings.TrimSpace(c8y(t, "usergroups", "get", "--id", name, "--select", "id", "-o", "csv"))
}

func TestE2EChangeGroups(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "admin")
	t.Logf("start to list: %v", term.wait("alex.archer"))
	t.Logf("groups of the first page: %v more", term.waitGone("..."))
	term.snap("1-list")

	before := groupsOf(t, "bo.hunter")
	term.send("/dyer")
	t.Logf("filter: %v", term.wait("10 of ", "filter: dyer"))
	term.send("\r")
	term.waitGone("...")
	term.send("  ")
	term.wait("2 marked")
	marked := markedUsers(term)
	if len(marked) != 2 {
		t.Fatalf("marked %v:\n%s", marked, term.text())
	}
	term.snap("2-filter")
	term.send("g")
	t.Logf("open groups: %v", term.wait("Groups for "+marked[0]+", "+marked[1], "maintenance"))
	term.send("main ")
	term.wait("add 2")
	term.send("\x15read") // ctrl+u, then the next filter
	term.wait("filter: read")
	term.send(" ")
	term.wait("remove 2")
	term.send("\x1b")
	term.wait("maintenance", "remove 2", "add 2")
	term.snap("3-groups")
	term.send("\r")
	term.wait("Run 2 commands?", "addUserToGroup --group maintenance --user "+marked[0]+","+marked[1])
	term.snap("4-confirm")
	if slices.Contains(groupsOf(t, marked[0]), groupID(t, "maintenance")) {
		t.Fatal("changed before the confirmation")
	}
	term.send("y")
	t.Logf("two commands with reload: %v", term.wait("done: add to maintenance (2 users)"))
	term.waitGone("...")
	term.snap("5-done")

	for _, user := range marked {
		groups := groupsOf(t, user)
		if !slices.Contains(groups, groupID(t, "maintenance")) || slices.Contains(groups, groupID(t, "readers")) {
			t.Errorf("groups of %s: %v", user, groups)
		}
	}
	if after := groupsOf(t, "bo.hunter"); !slices.Equal(before, after) {
		t.Errorf("another user changed: %v, before %v", after, before)
	}
	term.send("q")
	term.waitExit()
	if text := term.text(); !strings.Contains(text, "Commands which were run:") || !strings.Contains(text, "c8y userreferences addUserToGroup") {
		t.Errorf("the commands are not shown at the end:\n%s", text)
	}
}

// markedUsers reads the names of the marked rows
func markedUsers(term *terminal) []string {
	var list []string
	for line := range strings.Lines(term.text()) {
		if _, rest, ok := strings.Cut(line, "[x] "); ok {
			list = append(list, strings.Fields(rest)[0])
		}
	}
	return list
}

func TestE2EDisableAndEnable(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "admin")
	term.wait("alex.archer")
	term.send("/alex\r")
	term.wait("10 of ")
	term.send("a")
	term.wait("10 marked")
	term.send("d")
	term.wait("Run 1 command?", "--enabled=false")
	term.send("\x1b")
	term.wait("10 marked", "10 of ")
	if !enabled(t, "alex.archer") {
		t.Fatal("escape changed the user")
	}
	term.send("d")
	term.wait("Run 1 command?")
	term.send("y")
	t.Logf("disable up to 10 users with reload: %v", term.wait("done: disable"))
	if enabled(t, "alex.archer") || !enabled(t, "bo.hunter") {
		t.Error("wrong users are disabled")
	}
	// a single user, without a mark
	term.esc()
	term.send("/alex.archer\r")
	term.wait("Users  1 of ")
	term.send("e")
	term.wait("--id alex.archer --enabled=true")
	term.send("y")
	term.wait("done: enable (1 user)")
	if !enabled(t, "alex.archer") {
		t.Error("alex.archer is not enabled")
	}
	term.send("\x03")
	term.waitExit()
}

// A user is deleted while the list is open, so c8y fails for one of two users
func TestE2EFailedChange(t *testing.T) {
	parallel(t)
	c8y(t, "users", "create", "--userName", "zz.gone", "--template", "{enabled: true}", "--force")
	c8y(t, "users", "create", "--userName", "zz.here", "--template", "{enabled: true}", "--force")
	term := openAdmin(t, "", "admin")
	term.wait("alex.archer")
	term.send("/zz.\r")
	term.wait("2 of ")
	term.waitGone("...")
	term.send("a")
	term.wait("2 marked")
	c8y(t, "users", "delete", "--id", "zz.gone", "--force")
	term.send("dy")
	term.wait("Not everything was changed", "not done: disable for 1 user", "zz.gone", "404")
	term.snap("6-failed")
	if enabled(t, "zz.here") {
		t.Error("the other user was not changed")
	}
	term.esc()
	term.send("q")
	term.waitExit()
	c8y(t, "users", "delete", "--id", "zz.here", "--force")
}

func TestE2EDeviceUsers(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "admin")
	term.wait("alex.archer")
	term.send("u")
	term.wait("Device users  12 of 12", "device_pump-001")
	term.send("d")
	term.wait("--id device_pump-001 --enabled=false")
	term.send("y")
	term.wait("done: disable (1 user)")
	if enabled(t, "device_pump-001") {
		t.Error("the device user is still enabled")
	}
	term.send("q")
	term.waitExit()
}

func TestE2EReadOnlyModeAndDryRun(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "--sessionMode", "prod", "admin")
	term.wait("mode: prod (read-only)", "bo.hunter")
	term.send("ad")
	term.wait("read-only session")
	term.snap("7-read-only")
	term.send("q")
	term.waitExit()

	term = openAdmin(t, "", "--dry", "admin")
	term.wait("DRY RUN", "alex.archer")
	term.send("/bo.hunter\r")
	term.wait("1 of ")
	term.send("d")
	term.wait("Run 1 command?")
	term.send("y")
	term.wait("dry run, nothing was changed")
	if !enabled(t, "bo.hunter") {
		t.Error("the dry run changed the user")
	}
	term.send("q")
	term.waitExit()
}

// With this setting c8y always asks. It must not draw its question over the screen
func TestE2EForcedConfirmation(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "C8Y_SETTINGS_DEFAULTS_CONFIRM=true", "admin")
	term.wait("alex.archer")
	term.send("/bo.hunter\r")
	term.wait("1 of ")
	term.send("dy")
	term.wait("Not everything was changed", "did not confirm")
	if !enabled(t, "bo.hunter") {
		t.Error("the user was changed")
	}
}
