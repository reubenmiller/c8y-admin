//go:build !windows

package main

import (
	"encoding/base64"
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
	check  func() // ends the program and looks at the shell
	t      *testing.T
	pty    *os.File
	screen *cvt.SafeEmulator
	cmd    *exec.Cmd
	exited chan error
}

func openAdmin(t *testing.T, env string, args ...string) *terminal {
	t.Helper()
	return openTerminal(t, env, "c8y", args...)
}

// openTerminal starts a program in a terminal
func openTerminal(t *testing.T, env, name string, args ...string) *terminal {
	t.Helper()
	cmd := exec.Command(name, args...)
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
	term := openAdmin(t, "", "admin", "users")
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
	term := openAdmin(t, "", "admin", "users")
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
	term := openAdmin(t, "", "admin", "users")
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
	term := openAdmin(t, "", "admin", "users")
	term.wait("alex.archer")
	term.send("\t")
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
	term := openAdmin(t, "", "admin", "users")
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
	term := openAdmin(t, "", "admin", "tenants")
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
	term := openAdmin(t, "", "admin", "users")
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

// Over SSH the text goes to the terminal, which puts it in the clipboard
func TestE2ESelectText(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "admin")
	term.wait("Chiller 005")
	copied := make(chan string, 10)
	term.screen.RegisterOscHandler(52, func(data []byte) bool { copied <- string(data); return true })
	term.send("/pump 021\r\r")
	term.wait("─ Pump 021 ─", "SN-48140")
	for y, line := range strings.Split(term.text(), "\n") {
		if before, _, ok := strings.Cut(line, "SN-48140"); ok {
			x := ansi.StringWidth(before) + 1
			term.send(fmt.Sprintf("\x1b[<0;%d;%dM\x1b[<32;%d;%dM", x, y+1, x+7, y+1))
			time.Sleep(200 * time.Millisecond)
			term.snap("75-select")
			term.send(fmt.Sprintf("\x1b[<0;%d;%dm", x+7, y+1))
		}
	}
	term.wait(`Copied "SN-48140"`)
	select {
	case data := <-copied:
		if _, text, _ := strings.Cut(data, ";c;"); text != base64.StdEncoding.EncodeToString([]byte("SN-48140")) {
			t.Errorf("copied %q", data)
		}
	case <-time.After(waitTime):
		t.Error("nothing was sent to the terminal")
	}
	term.send("q")
	term.waitExit()
}

func TestE2EReadOnlyModeAndDryRun(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "--sessionMode", "prod", "admin", "users")
	term.wait("PROD read-only", "bo.hunter")
	term.send("ad")
	term.wait("Read-only session")
	term.snap("7-read-only")
	term.send("q")
	term.waitExit()

	term = openAdmin(t, "", "--dry", "admin", "users")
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
	term := openAdmin(t, "C8Y_SETTINGS_DEFAULTS_CONFIRM=true", "admin", "users")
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
	t.Logf("first page of the devices: %v", term.wait("Devices 100+", "● Chiller 005", "ID  "))
	term.wait("Groups      Porto")
	term.snap("20-devices")
	term.send("\x1b[F") // end
	t.Logf("second page: %v", term.wait("Devices 200+"))
	term.send("/valve 002")
	t.Logf("search: %v", term.wait("─ Valve 002", "SN-48007"))
	term.waitGone("Chiller")
	term.esc()
	term.send("\t")
	term.wait("╭─ Groups", "Berlin", "Turin")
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
	term.send("v")
	term.wait("▾ c8y_Firmware: {2}", "/ filter")
	term.snap("22-json")
	term.send("/software -url -.type\r")
	term.wait("▾ c8y_SoftwareList: [48]", "▸ 0: {3 of 4}", "properties")
	term.waitGone("c8y_Firmware")
	term.snap("30-filter")
	term.send("\x1b[Bl\x1b[B") // the first package, open it, its name
	term.wait("▾ 0: {3 of 4}")
	term.send("p")
	term.wait("Copied the path c8y_SoftwareList.0.name")
	// the filter stays for the next device
	term.send("\x1b")
	term.wait("─ Devices")
	term.esc()
	term.send("/pump 011\r\rv")
	term.wait("─ Pump 011 ─", "/ software -url -.type", "▾ 0: {3 of 4}")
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
	term.wait("Overview", "O hide", "$ ps", "$ uname -a")
	term.snap("25-page")
	term.send("orest\r")
	term.wait(`Send "Restart" to Pump 041?`)
	term.snap("26-restart")
	term.send("y") // the page shows it, without a dialog
	term.send("3")
	term.wait("Restart device", "executing")
	t.Logf("restart: %v", term.wait("✓ Restart: successful on 1 device"))
	term.snap("27-operations")
	term.send("s")
	term.send("nope\r") // one device: no question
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
	term.send("\rv/interval\r")
	term.wait("/ interval", "▾ demo_Settings: {1 of 4}", "interval: 30")
	term.send("e")
	term.wait("EDITOR IS OPEN")
	term.send("Y\r")
	term.wait("Change the JSON of Gateway 124?", `−   "interval": 30`, `+   "interval": 12345678901234567`)
	term.snap("31-edit-shown")
	term.send("y")
	term.wait("✓ Changed the JSON", "interval: 12345678901234567")
	doc = deviceDoc(t, id)
	for _, want := range []string{"Gateway 124", "12345678901234567", `"tags"`, `"low"`, `"unit"`, ":9.5"} { // with the colon, as a time can have 09.5 seconds
		if strings.Contains(doc, want) == (want == ":9.5") { // the editor would have changed 8.25, but it is hidden
			t.Errorf("%s: %s", want, doc)
		}
	}
	term.send("q")
	term.waitExit()
	leftFiles(t, "edit.json", "Gateway 124")
}

// leftFiles looks for temporary files of a test. Other tests, and an open "c8y admin", have some too
func leftFiles(t *testing.T, name, content string) {
	t.Helper()
	for _, pattern := range []string{"c8y-admin-*/", "c8y-admin-*/*/"} {
		files, err := filepath.Glob(filepath.Join(os.TempDir(), pattern+name))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if text, _ := os.ReadFile(file); strings.Contains(string(text), content) {
				t.Errorf("a temporary file is left: %s", file)
			}
		}
	}
}

// count runs a list command of c8y and returns the number of rows
func count(t *testing.T, args ...string) int {
	t.Helper()
	return len(strings.Fields(c8y(t, append(args, "--includeAll", "--select", "id", "-o", "csv")...)))
}

// 147 alarms are more than one page and more than one command
func TestE2EBulkAlarms(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "admin", "alarms")
	t.Logf("alarms: %v", term.wait("Alarms 100+", "status open ✕", "x actions"))
	term.snap("40-alarms")
	term.send("fj")
	term.esc()
	term.send("f\x1b[B\x1b[C\x1b[C\x1b[C\r") // the severity: critical and major, critical, major
	term.wait("severity major ✕", "Temperature sensor does not answer")
	term.waitGone("Pressure is above")
	major := count(t, "alarms", "list", "--severity", "MAJOR")
	if major < 60 {
		t.Fatalf("only %d alarms", major)
	}
	term.send("A")
	term.wait(fmt.Sprintf("%d selected", major))
	term.send("m")
	term.wait(fmt.Sprintf("Acknowledge %d alarms?", major))
	term.snap("41-acknowledge")
	term.send("y")
	t.Logf("acknowledge %d alarms: %v", major, term.wait(fmt.Sprintf("✓ Acknowledged %d alarms", major)))
	if n := count(t, "alarms", "list", "--severity", "MAJOR", "--status", "ACKNOWLEDGED"); n != major {
		t.Errorf("%d acknowledged", n)
	}
	if n := count(t, "alarms", "list", "--severity", "CRITICAL", "--status", "ACKNOWLEDGED"); n != 0 {
		t.Errorf("%d others acknowledged", n)
	}
	term.send("u")
	term.wait("Undo: ")
	term.send("y")
	term.waitGone("Undo: ")
	term.wait("✓ ")
	term.waitGone(" of 8")
	deadline := time.Now().Add(waitTime)
	for count(t, "alarms", "list", "--severity", "MAJOR", "--status", "ACTIVE") != major {
		if time.Now().After(deadline) {
			t.Fatal("not undone\n" + term.text())
		}
		time.Sleep(100 * time.Millisecond)
	}
	term.esc()
	term.esc()
	term.send("g")
	term.wait("Overview", "Measure")
	term.send("\x1b")
	term.wait("╭─ Alarms")
	term.send("q")
	term.waitExit()
}

func TestE2ERepositoryAndInstall(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "admin", "software")
	term.wait("Software 5", "nano", "Small text editor")
	term.send("/nano\r\r")
	term.wait("Software versions 3", "8.1", "7.2")
	term.snap("42-versions")
	term.send("\x1b")
	term.wait("Software 1")
	term.esc()
	term.send("n")
	term.wait("New software")
	term.send("e2e-tool\tapt\r")
	term.snap("43-new-software")
	term.wait("Create the software e2e-tool?", "Type", "apt", "Apply y")
	term.send("y")
	term.wait("✓ Created the software e2e-tool", "Software 6")

	term.send(":dev\r")
	term.wait("Devices 100+")
	term.send("/pump 09\r")
	term.wait("Pump 091", "Pump 096", "Devices 2 ")
	term.send("ao")
	term.wait("Send to 2 devices", "Install software")
	term.snap("44-operations")
	term.send("install\r")
	term.wait("Install software on 2 devices")
	term.send(" ")
	term.wait("Choose the software", "mosquitto")
	term.send("nano")
	term.waitGone("mosquitto")
	term.send("\r ")
	term.wait("8.1")
	term.send("8.1")
	term.waitGone("7.2")
	term.snap("45-choose-version")
	term.send("\r")
	term.waitGone("Choose the version")
	term.snap("46-install")
	term.send("\r")
	term.wait("Apply y", "to 2 devices?")
	term.send("y")
	t.Logf("install: %v", term.wait("✓ Pump 091  successful", "✓ Pump 096  successful"))
	term.snap("47-installed")
	id := deviceID(t, "Pump 091")
	if doc := c8y(t, "inventory", "get", "--id", id, "--select", "c8y_SoftwareList.**", "-o", "json", "-c"); !strings.Contains(doc, `"version":"8.1"`) || strings.Count(doc, `"nano"`) != 1 {
		t.Error(doc)
	}
	term.esc()
	term.send("q")
	term.waitExit()
}

// The bulk operation is created for a group, and the simulated devices finish it
func TestE2EBulkOperation(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "admin", "groups")
	term.wait("Lyon")
	term.send("/lyon\r")
	term.wait("Groups 1 ")
	term.send("orest\r")
	term.wait("Bulk operation for Lyon")
	term.send("\t\x150.02\r")
	term.snap("48-bulk")
	term.wait(`Send "Restart" to all devices of Lyon?`)
	term.send("y")
	term.wait("✓ ")
	term.send(":bulk\r")
	term.wait("Bulk operations 1", "Restart", "Lyon")
	deadline := time.Now().Add(20 * time.Second)
	// 6 of the devices are not available, so they never answer
	for !strings.Contains(term.text(), "44 of 50") {
		if time.Now().After(deadline) {
			t.Fatal(term.text())
		}
		term.send("r")
		time.Sleep(500 * time.Millisecond)
	}
	term.snap("49-bulk-operations")
	term.send("\r")
	term.wait("Operations 50", "Restart")
	term.send("q")
	term.waitExit()
}

func TestE2EGroupsAndBulkEdit(t *testing.T) {
	parallel(t)
	script := t.TempDir() + "/edit.sh"
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsed 's/\"interval\": 30/\"interval\": 60/' \"$1\" > \"$1.new\" && mv \"$1.new\" \"$1\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	term := openAdmin(t, "EDITOR="+script, "admin", "groups")
	term.wait("Berlin")
	term.send("n")
	term.wait("New device group")
	term.send("E2E group\r")
	term.wait("Apply y")
	term.send("y")
	term.wait("✓ Created the group E2E group")
	term.send("1")
	term.send(":devices\r/meter 10\r")
	term.wait("Meter 103", "Meter 108", "Devices 2 ")
	term.send("a+")
	term.wait("Add 2 devices to", "E2E group")
	term.send("e2e\r")
	term.wait("Add 2 devices to E2E group?")
	term.send("y")
	term.wait("✓ Added 2 devices to E2E group")
	group := strings.TrimSpace(c8y(t, "devicegroups", "list", "--query", "name eq 'E2E group'", "--select", "id", "-o", "csv"))
	if n := count(t, "devicegroups", "children", "list", "--id", group, "--childType", "asset"); n != 2 {
		t.Errorf("%d devices in the group", n)
	}
	term.send("ae")
	term.wait("Change the JSON of 2 devices?", `"interval": 60`)
	term.snap("50-edit-all")
	term.send("y")
	term.wait("✓ Changed the JSON of 2 devices")
	for _, name := range []string{"Meter 103", "Meter 108"} {
		if doc := deviceDoc(t, deviceID(t, name)); strings.Contains(doc, `"interval":30`) || !strings.Contains(doc, name) {
			t.Error(doc)
		}
	}
	term.send("u")
	term.wait("Undo: ")
	term.send("y")
	term.waitGone("Undo: ")
	term.wait("✓ Changed the JSON")
	if doc := c8y(t, "inventory", "get", "--id", deviceID(t, "Meter 108"), "--select", "demo_Settings.interval", "-o", "csv"); strings.TrimSpace(doc) != "30" {
		t.Error(doc)
	}
	term.send("q")
	term.waitExit()
}

// Create something in most of the other lists, and delete it again
func TestE2EAdministration(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "admin", "registration")
	term.wait("gateway-01", "Registration 6")
	term.send("ne2e-1,e2e-2\r")
	term.wait("Apply y", "e2e-1, e2e-2")
	term.send("y")
	term.wait("Registration 8", "✓ ")
	term.snap("51-registration")
	term.send("/e2e\raD")
	term.wait("Apply y")
	term.send("y")
	term.wait("✓ Deleted 2 device requests", "0 of 6")

	term.send(":options\r")
	term.wait("▾ demo.settings  3", "interval")
	term.snap("52-tree")
	term.send("z")
	term.wait("▸ demo.settings  3")
	term.send("/interval\re")
	term.wait("Value of interval")
	term.send("\x1545\r")
	term.wait("− 30", "+ 45")
	term.send("y")
	term.wait("✓ Changed the value of interval")
	if value := c8y(t, "tenantoptions", "get", "--category", "demo.settings", "--key", "interval", "--select", "value", "-o", "csv"); strings.TrimSpace(value) != "45" {
		t.Errorf("value %q", value)
	}
	term.snap("52-options")
	term.esc()

	term.send(":retention\r")
	term.wait("Retention rules ", "measurement", "demo_Door")
	term.snap("53-retention")
	term.send(":features\r")
	term.wait("core.example.private", "disabled")
	term.send(":applications\r")
	term.wait("cockpit", "smartrule")
	term.snap("54-applications")
	term.send(":certificates\r")
	term.wait("Tenant CA Certificate", "2034-")
	term.send(":audit\r")
	term.wait("Audit log", "User updated: The groups")
	term.snap("55-audit")
	if text := term.text(); strings.Index(text, "25 min ago") < 0 || strings.Index(text, "25 min ago") > strings.Index(text, "3 h ago") {
		t.Errorf("the newest records are not first:\n%s", text)
	}
	term.send(":events\r")
	term.wait("The cabinet was opened")
	term.send(":operations\r")
	term.wait("Restart device")
	term.snap("56-operations")
	term.send(":roles\r")
	term.wait("operators", "Shift leads")
	term.send("/operators\r\r")
	term.wait("Permissions 6", "ROLE_ALARM_READ")
	term.snap("57-permissions")
	term.send("q")
	term.waitExit()
}

func TestE2ENewUser(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "admin", "users")
	term.wait("alex.archer")
	term.send("n")
	term.wait("New user")
	term.send("e2e.new\te2e.new@example.com\x1b[B\x1b[B\x1b[B ")
	term.wait("Choose the groups", "operators")
	term.send("oper\t")
	term.send("\r")
	term.waitGone("Choose the groups")
	term.snap("58-new-user")
	term.send("\r")
	term.wait("Create the user e2e.new", "Apply y")
	term.send("y")
	term.wait("✓ Created the user e2e.new")
	term.send("/e2e.new\r")
	term.wait("1 of ")
	if !enabled(t, "e2e.new") || !slices.Contains(groupsOf(t, "e2e.new"), groupID(t, "operators")) {
		t.Error("the user was not created with the group")
	}
	term.send("D")
	term.wait("Delete ", "e2e.new", "can't be undone")
	term.snap("59-delete")
	term.send("y")
	term.wait("✓ Deleted")
	if out, err := exec.Command("c8y", "users", "get", "--id", "e2e.new").CombinedOutput(); err == nil {
		t.Errorf("still there: %s", out)
	}
	term.send("q")
	term.waitExit()
}

func TestE2EConfiguration(t *testing.T) {
	parallel(t)
	script := t.TempDir() + "/edit.sh"
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsed 's/1883/8884/' \"$1\" > \"$1.new\" && mv \"$1.new\" \"$1\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	term := openAdmin(t, "EDITOR="+script, "admin")
	term.wait("Chiller 005")
	term.send("/valve 102\r\r")
	term.wait("─ Valve 102 ─", "Config")
	term.send("7")
	term.wait("mosquitto.conf", "tedge.toml", "not yet", "O hide")
	term.send("\x1b[Bx")
	term.wait("Get it from the device", "/ filter", "starts its action")
	term.snap("69-menu")
	term.send("g") // the key of the menu, without a question
	term.wait("Get the configuration tedge.toml", "successful", "tedge.toml, ")
	term.snap("70-configuration")
	term.send("\r")
	term.wait("port = 1883", "Valve 102")
	term.snap("71-file")
	term.send("e")
	term.wait("Send the changed tedge.toml to Valve 102?", "− port = 1883", "+ port = 8884")
	term.snap("72-send")
	term.send("y")
	term.wait("Send the configuration tedge.toml", "tedge.toml (Valve 102, ")
	doc := deviceDoc(t, deviceID(t, "Valve 102"))
	if !strings.Contains(doc, "c8y_Configuration_tedge.toml") {
		t.Error(doc)
	}
	term.send("g")
	for range 10 { // until the device has sent it again
		term.send("\r")
		term.wait("of Valve 102, read")
		if strings.Contains(term.text(), "port = 8884") {
			break
		}
		term.esc()
		time.Sleep(500 * time.Millisecond)
	}
	term.wait("port = 8884")
	term.esc()
	term.send("p")
	term.wait("Choose the configuration of the type tedge.toml", "Line 1", "Test bench")
	term.esc()
	term.send("4")
	term.wait("tedge.toml was uploaded", "Type", "Data")
	term.snap("73-events")
	term.send("q")
	term.waitExit()
	leftFiles(t, "tedge.toml", "Valve 102")
}

// All sections of the page of a device
func TestE2EDeviceSections(t *testing.T) {
	parallel(t)
	id := strings.Fields(c8y(t, "inventory", "find", "--query", "type eq 'c8y_Service'", "--pageSize", "1", "--withParents", "--select", "additionParents.references.0.managedObject.name", "-o", "csv"))
	name := strings.Join(id, " ")
	term := openAdmin(t, "", "admin")
	term.wait("Chiller 005")
	term.send("/" + strings.ToLower(name) + "\r\r")
	term.wait("─ "+name+" ─", "Overview", "Services")
	term.snap("60-page")
	term.send("4")
	term.wait("The cabinet was opened")
	term.send("5")
	term.wait("c8y_Temperature.T", "demo_Pressure.inlet", " C", " bar")
	term.snap("61-measurements")
	term.send("6")
	term.wait("alsa-utils", "busybox", "all 48", "apt 44", "container 4")
	term.snap("62-software")
	term.send("f")
	term.wait("curl")
	term.send("f")
	term.waitGone("alsa-utils")
	term.send("/dns\r")
	term.wait("all 1", "container 0")
	term.esc()
	term.wait("alsa-utils")
	term.send("8")
	term.wait("tedge-agent", "mosquitto")
	term.snap("63-services")
	term.send("L")
	term.wait("╭─ Services", "tedge-agent")
	term.send("x")
	term.wait("Go to the device", "Edit JSON")
	term.snap("64-service-actions")
	term.esc()
	// the operation goes to the service, and its new status is read afterwards
	term.send("/mosquitto\r")
	term.wait("─ 1 ─╮", "start, stop, restart, rel")
	term.send("s")
	term.wait("Reload config")
	term.send("stop\r")
	term.wait("Stop mosquitto?")
	term.send("y")
	term.wait("successful")
	term.snap("65-service-stopped")
	term.esc()
	term.wait("✕ mosquitto")
	if got := strings.TrimSpace(c8y(t, "operations", "list", "--pageSize", "500", "--fragmentType", "c8y_ServiceCommand", "--select", "c8y_ServiceCommand.command,c8y_ServiceCommand.serviceName,status", "-o", "csv")); got != "STOP,mosquitto,SUCCESSFUL" {
		t.Errorf("%q", got)
	}
	term.send("q")
	term.waitExit()
}

// The types of the packages can be chosen, and the server filters them
func TestE2EFilterSoftwareByType(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "admin", "software")
	term.wait("mosquitto", "node-red")
	term.send("f")
	term.wait("Show only", "apk, apt, container")
	term.send("\x1b[C")
	term.wait("Type          apk")
	term.send("\r")
	term.wait("type apk", "Software 1 ")
	term.snap("66-software-of-a-type")
	term.send("q")
	term.waitExit()
}
