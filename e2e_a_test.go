//go:build !windows

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// openSection opens a section of the page of a device
func openSection(t *testing.T, term *terminal, device, key, want string) {
	t.Helper()
	term.wait("Chiller 005")
	term.send("/" + device + "\r\r")
	term.wait("─ "+device+" ─", "Overview")
	term.send(key)
	term.wait(want)
}

// saveTo replaces the path which the form suggests
func saveTo(term *terminal, path string) {
	term.wait("Save as")
	term.send("\x15" + path)
	term.wait(filepath.Base(path))
	term.send("\r")
}

func waitFile(t *testing.T, path string, parts ...string) string {
	t.Helper()
	var data []byte
	for start := time.Now(); time.Since(start) < waitTime; time.Sleep(20 * time.Millisecond) {
		data, _ = os.ReadFile(path)
		if len(data) > 0 && !bytesMissing(data, parts) {
			return string(data)
		}
	}
	t.Fatalf("%s has %q, not %q", path, data, parts)
	return ""
}

func bytesMissing(data []byte, parts []string) bool {
	for _, part := range parts {
		if !bytes.Contains(data, []byte(part)) {
			return true
		}
	}
	return false
}

func TestE2ELogFile(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "admin")
	openSection(t, term, "Pump 006", "9", "No log files were requested")
	term.send("g")
	term.wait("Get a log file from Pump 006", "software-management", "last 24 hours")
	term.snap("a1-get-log")
	term.send("\x15tedge-agent\t\tERROR\r")
	term.wait("✓ successful ")
	term.snap("a2-logs")
	term.send("\r")
	term.wait("Could not read the sensor", "of Pump 006, requested", "w save")
	term.snap("a3-log")
	term.send("/")
	term.wait("text to find", "regex ^R")
	term.send("SENSOR") // a capital letter counts
	term.wait("no match")
	term.send("\x15sensor")
	term.wait("/ sensor▏")
	term.waitGone("no match")
	term.snap("a12-search")
	term.send("\rn")
	term.wait("/ sensor", "2 of ")
	term.send("&pump \\d+ .*error\x12\r")
	term.wait("+ - lines around", "& pump")
	term.waitGone("No line matches")
	term.snap("a13-filter")
	term.esc()
	term.esc()
	term.wait("only matching lines")
	path := filepath.Join(t.TempDir(), "agent.log")
	term.send("w")
	saveTo(term, path)
	term.wait("Saved ")
	for _, line := range strings.Split(strings.TrimSpace(waitFile(t, path, "ERROR")), "\n") {
		if !strings.Contains(line, "Pump 006 tedge-agent: ERROR") {
			t.Fatalf("a line without the search text: %q", line)
		}
	}
	// the same file, saved by c8y
	other := filepath.Join(t.TempDir(), "again.log")
	term.send("w")
	saveTo(term, other)
	term.wait("Saved to")
	waitFile(t, other, "Pump 006 tedge-agent: ERROR")
	term.send("t")
	term.wait("Logs 2")
	term.send("q")
	term.waitExit()
}

func TestE2EPassthrough(t *testing.T) {
	parallel(t)
	id := deviceID(t, "Pump 011")
	list := func() string { return c8y(t, "remoteaccess", "configurations", "list", "--device", id, "-o", "json") }
	term := openAdmin(t, "", "admin")
	openSection(t, term, "Pump 011", "0", "No remote access configuration for this device")
	term.send("n")
	term.wait("New passthrough for Pump 011", "127.0.0.1")
	term.send("\x15web\r")
	term.wait("Add the passthrough web to Pump 011?")
	term.snap("a4-new-passthrough")
	term.send("y")
	term.wait("Added the passthrough web", "Passthrough", "127.0.0.1:22", "nothing stored")
	if got := list(); !strings.Contains(got, `"web"`) {
		t.Errorf("not created: %s", got)
	}
	term.send("D")
	term.wait("Delete the configuration web of Pump 011?")
	term.send("y")
	term.wait("No remote access configuration for this device")
	if got := list(); strings.Contains(got, `"web"`) {
		t.Errorf("not deleted: %s", got)
	}
	term.send("q")
	term.waitExit()
}

// startSSH opens the connection of Pump 001 in an interactive shell, with a script instead of ssh
func startSSH(t *testing.T, script string) *terminal {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	term := openTerminal(t, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "bash", "--norc", "--noprofile", "-i")
	term.send("PS1='shell> '; stty -a > " + filepath.Join(bin, "before") + "\r")
	term.wait("\nshell>")
	term.send("c8y admin\r")
	openSection(t, term, "Pump 001", "0", "display")
	term.wait("192.0.2.20:5900")
	if !strings.Contains(term.text(), "▌ ssh") {
		term.send("\x1b[B")
		term.wait("▌ ssh")
	}
	term.send("\r")
	term.check = func() {
		term.send("q")
		term.waitGone("Overview")
		term.send("stty -a > " + filepath.Join(bin, "after") + "; echo shell-$((40 + 2))\r")
		term.wait("shell-42")
		before, after := waitFile(t, filepath.Join(bin, "before"), "icanon"), waitFile(t, filepath.Join(bin, "after"), "icanon")
		if before != after {
			t.Errorf("the terminal is not as before:\n%s\n%s", before, after)
		}
	}
	return term
}

// Ctrl+C is for ssh only: neither c8y nor this program ends, and the shell does not come back
func TestE2EInterruptedSSH(t *testing.T) {
	parallel(t)
	term := startSSH(t, "echo 'demo-ssh: waiting for the device'\nexec sleep 60\n")
	term.wait("Connecting to Pump 001 with SSH", "demo-ssh: waiting for the device")
	term.snap("a9-ssh-waits")
	term.send("\x1a") // nor does Ctrl+Z stop it
	time.Sleep(200 * time.Millisecond)
	term.send("ls -l\r\x03")
	term.wait("Overview", "192.0.2.20:5900", "The SSH connection was cancelled")
	term.snap("a10-ssh-interrupted")
	term.check()
}

// A connection which breaks can leave everything of the program on the device switched on
func TestE2EBrokenSSH(t *testing.T) {
	parallel(t)
	term := startSSH(t, "stty raw -echo\nprintf '\\033[?1049h\\033[?1003h\\033[?1006h\\033[5;10r\\033[31;44mdemo-ssh: broken'\nsleep 1\nexit 255\n")
	term.wait("Press enter to go back")
	term.snap("a11-ssh-broken")
	term.send("\r")
	term.wait("Overview", "The SSH connection failed")
	term.check()
}

// The fake server has no device behind the connection, and ssh is replaced by a script which fails
func TestE2EFailedSSH(t *testing.T) {
	parallel(t)
	bin := t.TempDir()
	script := "#!/bin/sh\necho 'demo-ssh: Connection refused' >&2\nexit 255\n"
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	term := openAdmin(t, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "admin")
	openSection(t, term, "Pump 001", "0", "display")
	term.wait("192.0.2.20:5900")
	term.snap("a5-remote-access")
	// the passthrough is one of the two
	if !strings.Contains(term.text(), "▌ ssh") {
		term.send("\x1b[B")
		term.wait("▌ ssh")
	}
	term.send("\r")
	term.wait("demo-ssh: Connection refused", "Press enter to go back")
	term.snap("a6-ssh-failed")
	term.send("\r")
	term.wait("The SSH connection failed", "192.0.2.20:5900")
	term.send("U")
	term.wait("Connect to Pump 001")
	term.esc()
	term.waitGone("Connect to Pump 001")
	term.send("q")
	term.waitExit()
}

func TestE2EFileOfAnEvent(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "admin")
	openSection(t, term, "Pump 001", "4", "Self test finished")
	term.wait("selftest.log", "photo.png")
	term.snap("a7-events")
	if !strings.Contains(term.text(), "▌ Self test finished") {
		term.send("\x1b[H")
		term.wait("▌ Self test finished")
	}
	term.send("p")
	term.wait("Pressure sensor: ok", "of the event Self test finished")
	term.snap("a8-event-file")
	path := filepath.Join(t.TempDir(), "selftest.log")
	term.send("w")
	saveTo(term, path)
	term.wait("Saved ")
	waitFile(t, path, "Pressure sensor: ok")
	term.send("\x1b[B")
	term.wait("▌ Photo of the pump")
	term.send("p")
	term.wait("is not a text")
	picture := filepath.Join(t.TempDir(), "photo.png")
	term.send("w")
	saveTo(term, picture)
	term.wait("Saved to")
	waitFile(t, picture, "PNG")
	term.send("q")
	term.waitExit()

	// the list of all events shows the file too
	term = openAdmin(t, "", "admin", "events")
	term.wait("File", "52 B")
	term.snap("a9-events-list")
	term.send("q")
	term.waitExit()
}
