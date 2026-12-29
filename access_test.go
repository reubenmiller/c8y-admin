package main

import (
	"errors"
	"os/exec"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

const accessPath = "/service/remoteaccess/devices/101/configurations"

func startAccess(t *testing.T, mode, configs string) (*fakeBackend, *model, *[]string) {
	t.Helper()
	b, m := startDevices(t, mode)
	b.answers = map[string]string{}
	if configs != "" {
		b.answers[accessPath] = configs
	}
	var connected []string
	m.connect = func(cmd *exec.Cmd, _ string) tea.Cmd {
		connected = append(connected, strings.Join(cmd.Args[1:], " "))
		return nil
	}
	press(m, "enter 0")
	return b, m, &connected
}

const accessConfigs = `[
{"id":"5","name":"ssh","protocol":"PASSTHROUGH","hostname":"127.0.0.1","port":22,"credentials":{"type":"KEY_PAIR","username":"admin","privateKey":"SECRET1","password":"SECRET2"}},
{"id":"6","name":"screen","protocol":"VNC","hostname":"192.0.2.5","port":5900,"credentialsType":"PASS_ONLY","password":"SECRET3"}]`

func TestRemoteAccessOfADevice(t *testing.T) {
	_, m, _ := startAccess(t, "dev", accessConfigs)
	wantText(t, m, "Access 2", "Protocol", "Passthrough", "127.0.0.1:22", "user and key", "VNC", "192.0.2.5:5900", "password", "enter connect", "n new", "D delete")
	lacksText(t, m, "SECRET")
	for _, item := range m.pageItems() {
		if strings.Contains(string(item.Doc), "SECRET") {
			t.Errorf("a secret is kept: %s", item.Doc)
		}
	}
	press(m, "down")
	wantText(t, m, "enter open")
}

func TestConnectWithSSH(t *testing.T) {
	b, m, connected := startAccess(t, "dev", accessConfigs)
	press(m, "enter U")
	wantText(t, m, "Connect to Pump 1", "admin")
	typeText(m, "root")
	press(m, "enter")
	want := []string{"remoteaccess connect ssh --device 101 --configuration 5", "remoteaccess connect ssh --device 101 --configuration 5 --user root"}
	if len(*connected) != 2 || (*connected)[0] != want[0] || (*connected)[1] != want[1] {
		t.Errorf("connected %q", *connected)
	}
	wantRan(t, b)
	m.Update(sshMsg{errors.New("exit status 255"), true})
	wantText(t, m, "The SSH connection failed: exit status 255")
	m.Update(sshMsg{err: errors.New("exit status 1")}) // of the last command on the device
	lacksText(t, m, "exit status 1\n")
	m.Update(sshMsg{err: errInterrupted})
	wantText(t, m, "The SSH connection was cancelled")
	press(m, "down enter")
	wantRan(t, b, "applications open --application devicemanagement --device 101 --page remote_access")
}

func TestRemoteAccessInAReadOnlySession(t *testing.T) {
	b, m, connected := startAccess(t, "prod", accessConfigs)
	press(m, "enter")
	wantText(t, m, "Read-only session")
	press(m, "n")
	wantText(t, m, "Read-only session")
	press(m, "down enter") // opening the web UI changes nothing
	wantRan(t, b, "applications open --application devicemanagement --device 101 --page remote_access")
	if len(*connected) != 0 {
		t.Errorf("connected %q", *connected)
	}
}

func TestNewAndDeletePassthrough(t *testing.T) {
	b, m, _ := startAccess(t, "dev", accessConfigs)
	press(m, "n")
	wantText(t, m, "New passthrough for Pump 1", "127.0.0.1", "22", "No password or key")
	press(m, "enter")
	wantText(t, m, "Add the passthrough ssh to Pump 1?", "127.0.0.1:22")
	b.answers[accessPath] = `[]`
	press(m, "y")
	wantRan(t, b, "remoteaccess configurations create-passthrough --device 101 --name ssh --hostname 127.0.0.1 --port 22 --force")
	wantText(t, m, "No remote access configuration for this device") // read again
	b.ran = nil
	b.answers[accessPath] = accessConfigs
	press(m, "r D")
	wantText(t, m, "Delete the configuration ssh of Pump 1?", "Nobody can connect with it any more")
	press(m, "y")
	wantRan(t, b, "remoteaccess configurations delete --device 101 --id 5 --force")
}

func TestRemoteAccessNotAvailable(t *testing.T) {
	_, m, _ := startAccess(t, "dev", "")
	wantText(t, m, "Remote access is not available in this tenant")
	lacksText(t, m, "Could not load", "n new")
}

func TestWaitForEnter(t *testing.T) {
	r := strings.NewReader("abc\nrest")
	waitForEnter(r)
	if r.Len() != 4 {
		t.Errorf("left %d", r.Len())
	}
	out := &strings.Builder{}
	c := &terminalCommand{Cmd: exec.Command("false"), keep: true}
	c.SetStdin(strings.NewReader("\n"))
	c.SetStdout(out)
	c.SetStderr(out)
	if err := c.Run(); err == nil || !c.quick || !strings.Contains(out.String(), "Press enter to go back") {
		t.Errorf("%v %v %q", err, c.quick, out)
	}
}
