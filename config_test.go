package main

import (
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// startConfig opens the configuration of a device with two types
func startConfig(t *testing.T, mode string) (*fakeBackend, *model) {
	t.Helper()
	b, m := startDevices(t, mode)
	b.operations["op101"] = `{"status":"SUCCESSFUL"}`
	b.docs["101"] = strings.Replace(b.docs["101"], `"big"`, `"c8y_SupportedConfigurations":["tedge.toml","/etc/app.conf"],`+
		`"c8y_Configuration_tedge_toml":{"name":"Line 1","type":"tedge.toml","time":"2026-12-28T08:30:00Z","url":"https://x/1"},"big"`, 1)
	b.docs["101"] = strings.Replace(b.docs["101"], `"c8y_SupportedOperations":[`, `"c8y_SupportedOperations":["c8y_UploadConfigFile","c8y_DownloadConfigFile",`, 1)
	b.configEvents = map[string][]byte{"tedge.toml": []byte(`{"id":"e1","type":"tedge.toml","time":"2026-12-28T10:00:00Z","c8y_IsBinary":{"name":"tedge.toml","length":20}}`)}
	b.files = map[string]string{"e1": "[mqtt]\nport = 1883\n"}
	press(m, "r enter 7")
	return b, m
}

func TestConfigurationOfADevice(t *testing.T) {
	b, m := startConfig(t, "dev")
	wantText(t, m, "Configuration 2", "Installed", "/etc/app.conf", "not yet", "tedge.toml", "Line 1", "30 min ago")
	press(m, "enter")
	wantText(t, m, "did not send /etc/app.conf yet", "Press g to get it")
	press(m, "g")
	wantRan(t, b, `operations create --device 101 --data {"description":"Get the configuration /etc/app.conf","c8y_UploadConfigFile":{"type":"/etc/app.conf"}} --output json --compact --force`)
	press(m, "down enter")
	wantText(t, m, "[mqtt]", "port = 1883", "of Pump 1", "e edit and send")
	press(m, "esc x")
	wantText(t, m, "Get it from the device", "Send one of the repository", "Send a file of this computer")
}

func TestEditAndSendAConfiguration(t *testing.T) {
	b, m := startConfig(t, "dev")
	editor(m, func(s string) string { return s })
	press(m, "down e")
	wantText(t, m, "Nothing was changed")
	seen := editor(m, func(s string) string { return strings.Replace(s, "1883", "8883", 1) })
	press(m, "e")
	if len(*seen) != 1 || (*seen)[0] != b.files["e1"] {
		t.Errorf("the editor got %q", *seen)
	}
	wantText(t, m, "Send the changed tedge.toml to Pump 1?", "− port = 1883", "+ port = 8883", "stored in the repository")
	wantRan(t, b)
	press(m, "y")
	if len(b.ran) != 2 {
		t.Fatalf("%q\n%s", b.ran, screenText(m))
	}
	path := strings.Fields(b.ran[0][strings.Index(b.ran[0], "--file ")+7:])[0]
	if !strings.Contains(b.stored, "8883") {
		t.Errorf("stored %q", b.stored)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("the temporary file is still there")
	}
	if !strings.HasPrefix(b.ran[0], "configuration create --name tedge.toml (Pump 1, ") || !strings.Contains(b.ran[0], "--configurationType tedge.toml") {
		t.Error(b.ran[0])
	}
	if !strings.Contains(b.ran[1], `"c8y_DownloadConfigFile":{`) || !strings.Contains(b.ran[1], `"url":"https://x/new"`) || !strings.Contains(b.ran[1], `"type":"tedge.toml"`) {
		t.Error(b.ran[1])
	}
	_ = os.RemoveAll(m.tempDir)
}

func TestOutdatedConfiguration(t *testing.T) {
	b, m := startConfig(t, "dev")
	editor(m, func(s string) string { return s + "x" })
	press(m, "down e")
	lacksText(t, m, "Another file was installed")
	b.docs["101"] = strings.Replace(b.docs["101"], "2026-12-28T08:30:00Z", "2026-12-28T10:20:00Z", 1)
	press(m, "esc r e")
	wantText(t, m, "Another file was installed after this one was read")
	_ = os.RemoveAll(m.tempDir)
}

func TestConfigurationIsNotSentIfItCannotBeStored(t *testing.T) {
	b, m := startConfig(t, "dev")
	b.noStore = true
	editor(m, func(s string) string { return s + "x" })
	press(m, "down e y")
	if len(b.ran) != 1 {
		t.Errorf("%q", b.ran)
	}
	_ = os.RemoveAll(m.tempDir)
}

func TestSendAConfigurationOfTheRepository(t *testing.T) {
	b, m := startConfig(t, "dev")
	b.lists = map[list]map[string]string{configurationList: {"5": `{"id":"5","name":"Line 5","configurationType":"tedge.toml","url":"https://x/5"}`}}
	press(m, "down p")
	wantText(t, m, "Choose the configuration of the type tedge.toml", "Line 5")
	if q := b.finds[len(b.finds)-1]; q.Filter["type"] != "tedge.toml" {
		t.Errorf("%+v", q)
	}
	press(m, "enter")
	wantText(t, m, `Send "Send the configuration Line 5" to Pump 1?`)
	press(m, "y")
	if len(b.ran) != 1 || !strings.Contains(b.ran[0], `"url":"https://x/5"`) {
		t.Errorf("%q", b.ran)
	}
}

func TestReadOnlyConfiguration(t *testing.T) {
	b, m := startConfig(t, "prod")
	lacksText(t, m, "g get")
	for _, key := range []string{"g", "e", "p", "i"} {
		press(m, "down "+key)
		wantText(t, m, "Read-only session (mode prod)")
	}
	press(m, "enter")
	wantText(t, m, "port = 1883")
	lacksText(t, m, "edit and send")
	wantRan(t, b)
}

func TestFileNameOfAConfiguration(t *testing.T) {
	for kind, want := range map[string]string{"tedge.toml": "tedge.toml", "/etc/app.conf": "etc_app.conf", "../..": "configuration", "": "configuration"} {
		if got := fileName(kind); got != want {
			t.Errorf("%q: %q", kind, got)
		}
	}
}

func TestRefreshKeepsWhatIsOutdated(t *testing.T) {
	_, m := startConfig(t, "dev")
	part := m.details[m.open.key].parts[configurationSection]
	msg := refreshMsg{m.open.key, m.refresh}
	m.readAgain(msg)
	if part.old {
		t.Error("the regular refresh reads the configurations again")
	}
	m.outdated(devicesList, m.open.key.id) // after an operation
	m.readAgain(msg)
	if !part.old {
		t.Error("the refresh forgets that an operation changed the configurations")
	}
}

func startSoftware(t *testing.T) (*fakeBackend, *model) {
	t.Helper()
	b, m := startDevices(t, "dev")
	b.docs["101"] = strings.Replace(b.docs["101"], `"big"`, `"c8y_SoftwareList":[{"name":"nano","version":"8.1","softwareType":"apt"},{"name":"vim","version":"9","softwareType":"apt"},`+
		`{"name":"web","version":"1","softwareType":"container"},{"name":"plain","version":"1"}],"big"`, 1)
	press(m, "r enter 6")
	return b, m
}

func TestFilterTheSoftwareOfADevice(t *testing.T) {
	_, m := startSoftware(t)
	wantText(t, m, "all 4", "apt 2", "container 1", "without type 1", "f  all")
	press(m, "f")
	wantText(t, m, "nano", "vim")
	lacksText(t, m, "plain  ", "web  ")
	press(m, "/ v i")
	wantText(t, m, "all 1", "apt 1", "container 0", "vim")
	lacksText(t, m, "nano")
	press(m, "enter f")
	wantText(t, m, "No software matches the filter")
	press(m, "esc")
	wantText(t, m, "all 4", "plain", "web")
	press(m, "F")
	wantText(t, m, "plain")
	lacksText(t, m, "nano")
	clickOn(t, m, "container 1", 2)
	wantText(t, m, "web")
	lacksText(t, m, "nano")
	press(m, "esc / q esc")
	wantText(t, m, "nano")
	press(m, "esc")
	if m.focus == onPage {
		t.Error("escape without a filter goes back")
	}
}

func TestFilteredSoftwareIsTheOneAtTheCursor(t *testing.T) {
	_, m := startSoftware(t)
	press(m, "/ w e b enter enter")
	wantText(t, m, `softwareType: "container"`)
}

func TestMenusWrapAround(t *testing.T) {
	_, m := startDevices(t, "dev")
	press(m, "x")
	last := len(m.menu.shown()) - 1
	press(m, "up")
	if m.menu.cursor != last {
		t.Errorf("cursor %d, not %d", m.menu.cursor, last)
	}
	press(m, "down")
	if m.menu.cursor != 0 {
		t.Errorf("cursor %d", m.menu.cursor)
	}
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if m.menu.cursor != 0 {
		t.Error("the wheel stops at the ends")
	}
	press(m, "/ z z z z up down") // nothing matches
	if m.menu.cursor != 0 {
		t.Errorf("cursor %d", m.menu.cursor)
	}
}

func TestKeysOfAMenu(t *testing.T) {
	b, m := startConfig(t, "dev")
	press(m, "x")
	wantText(t, m, "/ filter", "starts its action")
	press(m, "z space") // not a key of the menu
	wantText(t, m, "Get it from the device")
	press(m, "g")
	if len(b.ran) != 1 || !strings.Contains(b.ran[0], getConfig) || m.popup != noPopup {
		t.Errorf("%q", b.ran)
	}
	b.ran = nil
	press(m, "x / g") // now it is the filter
	wantText(t, m, "Get it from the device")
	lacksText(t, m, "Send a file")
	wantRan(t, b)
	press(m, "esc")
	wantText(t, m, "Send a file", "starts its action")
	press(m, "esc")
	if m.popup != noPopup {
		t.Error("the menu is still open")
	}
	press(m, "esc x s")
	wantText(t, m, "Shell command on Pump 1")
	press(m, "esc o r e s t a") // without keys, typing filters
	wantText(t, m, "Send to Pump 1", "Restart")
	lacksText(t, m, "Install software")
}

func TestKeysOfAMenuAreUnique(t *testing.T) {
	for l := range listCount {
		seen := map[string]string{"/": "the filter", "enter": "choose"}
		for _, a := range actionsOf(l) {
			if a.key != "" && seen[a.key] != "" {
				t.Errorf("%s: %q is for %q and %q", l.spec().title, a.key, seen[a.key], a.label)
			}
			seen[a.key] = a.label
		}
	}
}

func TestEventsShowTheirType(t *testing.T) {
	b, m := startDevices(t, "dev")
	b.lists = map[list]map[string]string{eventsList: {
		"1": `{"id":"1","type":"demo_Door","text":"The door was opened","time":"2026-12-28T10:00:00Z","source":{"id":"101"},"demo_Door":{"open":true},"count":3}`,
		"2": `{"id":"2","type":"log","text":"Log file","time":"2026-12-28T09:00:00Z","source":{"id":"101"},"c8y_IsBinary":{"name":"a.log","length":2000}}`}}
	press(m, "enter 4")
	wantText(t, m, "Event", "Type", "Data", "The door was opened", "demo_Door", "count=3", "a.log, 2.0 KB")
}

func TestOperationsAreAlwaysOnThePageOfADevice(t *testing.T) {
	b, m := startDevices(t, "dev")
	b.activity.Operations = []Item{
		{ID: "o1", Title: "Restart", Status: "FAILED", Time: m.now().Add(-time.Hour), Doc: []byte(`{"failureReason":"no power"}`)},
	}
	b.operations["op101"] = `{"status":"SUCCESSFUL","c8y_Command":{"text":"id","result":"\nuid=0\n"}}`
	press(m, "enter")
	for _, key := range []string{"1", "2", "4", "5", "6", "7", "8", "9"} {
		press(m, key)
		wantText(t, m, "─ Operations", "Restart  no power", "failed", "1 h ago", "O hide")
	}
	press(m, "3")
	lacksText(t, m, "O hide")
	press(m, "6 s i d enter esc")
	wantText(t, m, "$ id  uid=0", "successful", "just now")
	press(m, "O")
	lacksText(t, m, "O hide", "no power")
	press(m, "O")
	clickOn(t, m, "Restart  no power", 2)
	wantText(t, m, `failureReason: "no power"`)
	press(m, "esc")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 15})
	lacksText(t, m, "O hide")
}

func TestPageOfADeviceFitsTheTerminal(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {40, 10}, {20, 5}, {5, 2}, {96, 20}, {200, 50}, {140, 40}} {
		b, m := startConfig(t, "dev")
		b.activity.Operations = []Item{{ID: "o1", Title: strings.Repeat("漢字 ", 40), Status: "EXECUTING", Time: m.now(), Doc: []byte(`{}`)}}
		b.docs["101"] = strings.Replace(b.docs["101"], `"big"`, `"c8y_SoftwareList":[{"name":"`+strings.Repeat("long", 40)+`","softwareType":"`+strings.Repeat("type", 30)+`"},{"name":"b"}],"big"`, 1)
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		for _, keys := range []string{"1", "2", "3", "4", "5", "6", "/ l o", "enter", "f", "7", "x", "esc", "down enter", "esc", "8", "9", "O"} {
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
