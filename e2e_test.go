//go:build !windows

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "SSH_CONNECTION=test", env) // over SSH the clipboard of this computer is not used
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 30, Cols: 120})
	if err != nil {
		t.Fatal(err)
	}
	term := &terminal{t: t, pty: f, screen: cvt.NewSafeEmulator(120, 30), cmd: cmd, exited: make(chan error, 1)}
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

// snap shows the screen in the log of the test. With SNAPSHOTS=<folder> it is also written with
// colors to a file
func (term *terminal) snap(name string) {
	term.t.Helper()
	term.t.Logf("%s\n%s", name, term.text())
	if folder := os.Getenv("SNAPSHOTS"); folder != "" {
		_ = os.WriteFile(folder+"/"+name+".ansi", []byte(term.screen.Render()), 0o600)
	}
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
	t.Logf("groups of the first page: %v more", term.waitGone("···"))
	term.snap("1-list")

	before := groupsOf(t, "bo.hunter")
	term.send("/dyer")
	t.Logf("search: %v", term.wait("10 of "))
	term.send("\r")
	term.waitGone("···")
	term.send("  ")
	term.wait("2 selected")
	marked := markedUsers(term)
	if len(marked) != 2 {
		t.Fatalf("selected %v:\n%s", marked, term.text())
	}
	term.snap("2-search")
	term.send("g")
	t.Logf("open groups: %v", term.wait(marked[0]+", "+marked[1], "type to filter"))
	term.send("main ")
	term.wait("+ maintenance", "add 2")
	term.send("\x15read") // ctrl+u, then the next filter
	term.wait("/ read")
	term.send(" ")
	term.wait("− readers", "remove 2")
	term.esc()
	term.wait("+ maintenance", "− readers", "Review 2 changes")
	term.snap("3-groups")
	term.send("\r")
	term.wait("Make these 2 changes?", "Add 2 users to maintenance", "Remove 2 users from readers", marked[0]+", "+marked[1])
	term.snap("4-confirm")
	term.send("c")
	term.wait("c8y userreferences addUserToGroup --group maintenance")
	if slices.Contains(groupsOf(t, marked[0]), groupID(t, "maintenance")) {
		t.Fatal("changed before the confirmation")
	}
	term.send("y")
	done := "Added 2 users to maintenance, Removed 2 users from readers"
	t.Logf("two commands with reload: %v", term.wait(done))
	term.snap("5-done")

	check := func(maintenance bool) {
		t.Helper()
		for _, user := range marked {
			groups := groupsOf(t, user)
			if slices.Contains(groups, groupID(t, "maintenance")) != maintenance || slices.Contains(groups, groupID(t, "readers")) == maintenance {
				t.Errorf("groups of %s: %v", user, groups)
			}
		}
	}
	check(true)
	term.send("u")
	term.wait("Undo: make these 2 changes?")
	term.send("y")
	term.wait("Added 2 users to readers, Removed 2 users from maintenance")
	check(false)
	if after := groupsOf(t, "bo.hunter"); !slices.Equal(before, after) {
		t.Errorf("another user changed: %v, before %v", after, before)
	}
	term.send("q")
	term.waitExit()
	if text := term.text(); !strings.Contains(text, "Commands which were run:") || !strings.Contains(text, "c8y userreferences addUserToGroup") {
		t.Errorf("the commands are not shown at the end:\n%s", text)
	}
}

// markedUsers reads the names of the selected rows
func markedUsers(term *terminal) []string {
	var list []string
	for line := range strings.Lines(term.text()) {
		for _, state := range []string{symOn, symOff} {
			if _, rest, ok := strings.Cut(line, symYes+" "+state+" "); ok {
				list = append(list, strings.Fields(rest)[0])
			}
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
	term.wait("10 selected")
	term.send("d")
	term.wait("Disable ", "Apply y")
	term.esc()
	term.wait("10 selected", "10 of ")
	term.waitGone("Apply y")
	if !enabled(t, "alex.archer") {
		t.Fatal("escape changed the user")
	}
	term.send("d")
	term.wait("Apply y")
	term.send("y")
	t.Logf("disable up to 10 users with reload: %v", term.wait("✓ Disabled "))
	if enabled(t, "alex.archer") || !enabled(t, "bo.hunter") {
		t.Error("wrong users are disabled")
	}
	// a single user, without a mark
	term.esc()
	term.send("/alex.archer\r")
	term.wait("─ 1 of ")
	term.send("e")
	term.wait("Enable 1 user?")
	term.send("y")
	term.wait("✓ Enabled 1 user")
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
	term.waitGone("···")
	term.send("a")
	term.wait("2 selected")
	c8y(t, "users", "delete", "--id", "zz.gone", "--force")
	term.send("dy")
	term.wait("Not everything was changed")
	term.send("c")
	term.wait("Disable 2 users", "Not changed: zz.gone", "404", "try again")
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
	term.send("2")
	term.wait("Device users 12", "device_pump-001")
	term.send("d")
	term.wait("Disable 1 user")
	term.send("y")
	term.wait("✓ Disabled 1 user")
	if enabled(t, "device_pump-001") {
		t.Error("the device user is still enabled")
	}
	term.send("q")
	term.waitExit()
}

func TestE2EOneGroup(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "admin")
	term.wait("alex.archer")
	term.send("f")
	term.wait("Show users in one group", "Shift leads")
	term.send("shift\r")
	t.Logf("users in one group: %v", term.wait("18 of ", "group Shift leads ✕"))
	term.waitGone("···")
	term.snap("8-one-group")
	term.esc()
	term.waitGone("group Shift leads ✕")
	term.send("q")
	term.waitExit()
}

func applicationsOf(t *testing.T, tenant string) []string {
	t.Helper()
	return strings.Split(strings.TrimSpace(c8y(t, "tenants", "applications", "list", "--tenant", tenant, "--pageSize", "100", "--select", "application.name", "-o", "csv")), "\n")
}

func TestE2ETenants(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "admin")
	term.wait("alex.archer")
	term.send("5")
	t.Logf("tenants: %v", term.wait("Tenants 25", "Acme Works"))
	term.waitGone("···")
	term.snap("9-tenants")
	term.send("/fjord\r")
	term.wait("2 of 25")
	term.send("ag")
	term.wait("2 tenants", "t20006, t20018", "type to filter", "✓ cockpit")
	term.send("report-agent ")
	term.wait("add 2")
	term.send("\x15cockpit ")
	term.wait("remove 2")
	term.send("\r")
	term.wait("Subscribe 2 tenants to report-agent")
	term.send("c")
	term.wait("printf '%s\\n' t20006 t20018 | c8y tenants applications enable --tenant - --application report-agent")
	term.snap("10-confirm-tenants")
	term.send("y")
	t.Logf("two commands for two tenants with reload: %v", term.wait("Subscribed 2 tenants to report-agent, Unsubscribed 2 tenants from cockpit"))
	for _, tenant := range []string{"t20006", "t20018"} {
		if apps := applicationsOf(t, tenant); !slices.Contains(apps, "report-agent") || slices.Contains(apps, "cockpit") {
			t.Errorf("applications of %s: %v", tenant, apps)
		}
	}
	if apps := applicationsOf(t, "t20001"); !slices.Contains(apps, "cockpit") {
		t.Errorf("another tenant changed: %v", apps)
	}
	term.esc()
	term.send("foee\r")
	t.Logf("tenants with one application: %v", term.wait("4 of 25", "application oee ✕"))
	term.send("q")
	term.waitExit()
}

// click sends a click of the left button on the first place with this text
func (term *terminal) click(text string) {
	term.t.Helper()
	for y, line := range strings.Split(term.text(), "\n") {
		if before, _, ok := strings.Cut(line, text); ok {
			x := ansi.StringWidth(before) + 2
			term.send(fmt.Sprintf("\x1b[<0;%d;%dM\x1b[<0;%d;%dm", x, y+1, x, y+1))
			return
		}
	}
	term.t.Fatalf("no %q on the screen:\n%s", text, term.text())
}

func TestE2EMouse(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "admin")
	term.wait("alex.archer")
	term.click("Device users")
	term.wait("device_pump-002")
	term.click("● device_pump-002")
	term.wait("─ device_pump-002 ", "· operators")
	term.click("· operators")
	term.wait("+ operators", "Review 1 change")
	term.click("Review 1 change")
	term.wait("Add 1 user to operators?")
	term.click("Apply y")
	term.wait("✓ Added 1 user to operators")
	if !slices.Contains(groupsOf(t, "device_pump-002"), groupID(t, "operators")) {
		t.Error("the group was not added")
	}
	term.click("q quit")
	term.waitExit()
}

func TestE2EReadOnlyModeAndDryRun(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "--sessionMode", "prod", "admin")
	term.wait("PROD read-only", "bo.hunter")
	term.send("ad")
	term.wait("Read-only session")
	term.snap("7-read-only")
	term.send("q")
	term.waitExit()

	term = openAdmin(t, "", "--dry", "admin")
	term.wait("DRY RUN", "alex.archer")
	term.send("/bo.hunter\r")
	term.wait("1 of ")
	term.send("d")
	term.wait("Disable 1 user? (dry run)")
	term.send("y")
	term.wait("Dry run, nothing was changed")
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
	term.wait("Not everything was changed")
	term.send("c")
	term.wait("did not confirm")
	if !enabled(t, "bo.hunter") {
		t.Error("the user was changed")
	}
}

func deviceID(t *testing.T, name string) string {
	t.Helper()
	id := strings.TrimSpace(c8y(t, "devices", "list", "--query", fmt.Sprintf("name eq '%s'", name), "--select", "id", "-o", "csv"))
	if id == "" {
		t.Fatalf("no device %s", name)
	}
	return id
}

func deviceDoc(t *testing.T, id string) string {
	t.Helper()
	return c8y(t, "inventory", "get", "--id", id, "-o", "json")
}

func TestE2EDevices(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "admin")
	term.wait("alex.archer")
	term.send("3")
	t.Logf("first page of the devices: %v", term.wait("Devices 100+", "● Chiller 005", "ID  "))
	term.wait("Groups      Porto")
	term.snap("20-devices")
	term.send("\x1b[F") // end
	t.Logf("second page: %v", term.wait("Devices 200+"))
	term.send("/valve 002")
	t.Logf("search: %v", term.wait("─ Valve 002", "SN-48007"))
	term.waitGone("Chiller")
	term.esc()
	term.send("4")
	term.wait("Device groups 5", "Berlin", "Turin")
	term.snap("21-groups")
	term.send("/tur")
	term.wait("─ Turin")
	term.waitGone("Berlin")
	term.esc()
	term.wait("Berlin", "Lyon")
	term.send("\x1b[H") // home
	term.wait("─ Berlin")
	term.send("\r")
	term.wait("group Berlin ✕", "Devices 50", "Pump 001")
	term.send("/pump 001\r")
	term.wait("Devices 1 ", "─ Pump 001")
	term.send("\r")
	term.wait("Overview", "Alarms", "SN-48000", "Berlin")
	term.send("4")
	term.wait("▾ c8y_Firmware: {2}", "/ filter")
	term.snap("22-json")
	term.send("/software -url -.type\r")
	term.wait("▾ c8y_SoftwareList: [48]", "▸ 0: {2 of 3}", "properties")
	term.waitGone("c8y_Firmware")
	term.snap("30-filter")
	term.send("\x1b[B\x1b[C\x1b[B") // the first package, open it, its name
	term.wait("▾ 0: {2 of 3}")
	term.send("p")
	term.wait("Copied the path c8y_SoftwareList.0.name")
	// the filter stays for the next device
	term.send("\x1b")
	term.wait("─ Devices")
	term.esc()
	term.send("/pump 011\r\r4")
	term.wait("─ Pump 011 ─", "/ software -url -.type", "▾ 0: {2 of 3}")
	term.waitGone("c8y_Firmware")
	if got := c8y(t, "inventory", "get", "--id", deviceID(t, "Pump 011"), "--select", "c8y_SoftwareList.0.name", "-o", "json"); !strings.Contains(got, `"alsa-utils"`) || strings.Contains(got, "bash") {
		t.Errorf("the copied path does not work for --select: %s", got)
	}
	term.send("q")
	term.waitExit()
}

func TestE2EShellCommand(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "admin")
	term.wait("alex.archer")
	term.send("3")
	term.wait("Chiller 005")
	term.send("/pump 04\r")
	term.wait("Pump 041", "Pump 046")
	term.waitGone("Chiller")
	term.send("  s")
	term.wait("Shell command on 2 devices")
	term.send("uname -a")
	term.snap("23-shell")
	term.send("\r")
	term.wait("Run this shell command on 2 devices?", "$ uname -a")
	term.send("y")
	term.wait("Waiting for the result")
	t.Logf("result: %v", term.wait("Linux Pump 041", "Linux Pump 046", "✓ Pump 041  successful"))
	term.snap("24-result")
	term.send("s")
	term.wait("Shell command on 2 devices")
	term.send("ps\ry")
	term.wait("/usr/bin/worker --id 3")
	term.esc()
	term.send(" s")
	term.wait("Shell command on Pump 041") // the second mark was removed again
	term.esc()                             // the dialog, then the search, then the mark
	term.esc()
	term.esc()
	term.waitGone("selected")
	term.send("/pump 041\r\r") // the second enter comes before the result
	term.wait("Overview", "Last operations", "$ ps", "$ uname -a")
	term.snap("25-page")
	term.send("o\x1b[B\r")
	term.wait(`Send "Restart" to Pump 041?`)
	term.snap("26-restart")
	term.send("y")
	term.wait("Waiting for the result")
	term.esc()
	term.send("3")
	term.wait("Restart device", "executing")
	t.Logf("restart: %v", term.wait("✓ Restart: successful on 1 device"))
	term.snap("27-operations")
	term.send("s")
	term.send("nope\ry")
	term.wait("✕ Pump 041  failed", "nope: not found")
	term.send("q")
	term.send("q")
	term.waitExit()
	operations := c8y(t, "operations", "list", "--device", deviceID(t, "Pump 041"), "--select", "status,c8y_Command.text,description", "-o", "csv")
	if got := strings.Count(operations, "\n"); got != 4 {
		t.Errorf("%d operations:\n%s", got, operations)
	}
}

func TestE2EEditJSON(t *testing.T) {
	parallel(t)
	// the "editor" reads a key from the terminal, so it must have the terminal for itself
	script := t.TempDir() + "/edit.sh"
	if err := os.WriteFile(script, []byte(`#!/bin/sh
echo "EDITOR IS OPEN"
read -r answer
sed 's/"interval": 30/"interval": 12345678901234567/; s/"Gateway 124"/"Gateway '"$answer"'"/; s/ 8.25/ 9.50/' "$1" > "$1.new" && mv "$1.new" "$1"
`), 0o700); err != nil {
		t.Fatal(err)
	}
	id := deviceID(t, "Gateway 124")
	term := openAdmin(t, "EDITOR="+script, "admin")
	term.wait("alex.archer")
	term.send("3")
	term.wait("Chiller 005")
	term.send("/gateway 124\r")
	term.wait("─ Gateway 124")
	term.waitGone("Chiller")
	term.send("e")
	term.wait("EDITOR IS OPEN")
	term.send("X\r")
	term.wait("Change the JSON of Gateway 124?", `+ "name": "Gateway X"`, `+   "interval": 12345678901234567`)
	term.snap("28-edit")
	if doc := deviceDoc(t, id); strings.Contains(doc, "Gateway X") {
		t.Error("the device was changed without the confirmation")
	}
	term.send("y")
	term.wait("✓ Changed the JSON of Gateway 124")
	doc := deviceDoc(t, id)
	for _, want := range []string{"Gateway X", "12345678901234567", `"tags"`, `"responseInterval"`} {
		if !strings.Contains(doc, want) {
			t.Errorf("%s is missing: %s", want, doc)
		}
	}
	term.send("u")
	term.wait("Undo: change the JSON", `+ "name": "Gateway 124"`)
	term.send("y")
	term.waitGone("Undo:")
	term.wait("✓ Changed the JSON")
	if doc := deviceDoc(t, id); !strings.Contains(doc, "Gateway 124") || strings.Contains(doc, "12345678901234567") {
		t.Error(doc)
	}
	// with a filter, the editor only gets what is shown, and the rest of the fragment stays
	term.send("\r4/interval\r")
	term.wait("/ interval", "▾ demo_Settings: {1 of 4}", "interval: 30")
	term.send("e")
	term.wait("EDITOR IS OPEN")
	term.send("Y\r")
	term.wait("Change the JSON of Gateway 124?", `−   "interval": 30`, `+   "interval": 12345678901234567`)
	term.snap("31-edit-shown")
	term.send("y")
	term.wait("✓ Changed the JSON", "interval: 12345678901234567")
	doc = deviceDoc(t, id)
	for _, want := range []string{"Gateway 124", "12345678901234567", `"tags"`, `"low"`, `"unit"`, "9.5"} {
		if strings.Contains(doc, want) == (want == "9.5") { // the editor would have changed 8.25, but it is hidden
			t.Errorf("%s: %s", want, doc)
		}
	}
	term.send("q")
	term.waitExit()
	if left := leftFiles(t); len(left) > 0 {
		t.Errorf("temporary files are left: %v", left)
	}
}

func leftFiles(t *testing.T) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(os.TempDir(), "c8y-admin-*", "edit.json"))
	if err != nil {
		t.Fatal(err)
	}
	return found
}
