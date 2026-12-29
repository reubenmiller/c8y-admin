package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// typeText types into the field of a form, in place of what is there
func typeText(m *model, text string) {
	press(m, "ctrl+u")
	for _, r := range text {
		name := string(r)
		if r == ' ' {
			name = "space"
		}
		_, cmd := m.Update(keyMsg(name))
		drain(m, cmd)
	}
}

const logOperations = `{"operations":[
{"id":"1","deviceId":"101","status":"SUCCESSFUL","creationTime":"2026-12-28T10:00:00Z","c8y_LogfileRequest":{"logFile":"tedge-agent",
 "dateFrom":"2026-12-28T09:00:00+0000","dateTo":"2026-12-28T10:00:00+0000","searchText":"ERROR","maximumLines":50,
 "file":"https://evil.example.com/event/events/77/binaries"}},
{"id":"2","deviceId":"101","status":"FAILED","failureReason":"no such log","creationTime":"2026-12-28T09:00:00Z","c8y_LogfileRequest":{"logFile":"mosquitto"}},
{"id":"3","deviceId":"101","status":"PENDING","creationTime":"2026-12-28T08:00:00Z","c8y_LogfileRequest":{"logFile":"software-management"}},
{"id":"4","deviceId":"101","status":"SUCCESSFUL","creationTime":"2026-12-28T07:00:00Z","c8y_Restart":{}}
]}`

func startLogs(t *testing.T, mode string) (*fakeBackend, *model) {
	t.Helper()
	b, m := startDevices(t, mode)
	b.operations["op101"] = `{"status":"SUCCESSFUL"}`
	b.docs["101"] = strings.Replace(b.docs["101"], `"big"`, `"c8y_SupportedLogs":["tedge-agent","mosquitto"],"big"`, 1)
	b.docs["101"] = strings.Replace(b.docs["101"], `"c8y_SupportedOperations":[`, `"c8y_SupportedOperations":["c8y_LogfileRequest",`, 1)
	b.answers = map[string]string{"/devicecontrol/operations": logOperations}
	b.files = map[string]string{"77": "line one\nERROR two\n"}
	press(m, "r enter 9")
	return b, m
}

func TestLogsOfADevice(t *testing.T) {
	b, m := startLogs(t, "dev")
	wantText(t, m, "Logs 3", "Period", "Requested", "tedge-agent", "ERROR", "successful", "failed", "pending")
	lacksText(t, m, "c8y_Restart")
	if len(b.asked) == 0 || !strings.Contains(b.asked[0], "deviceId=101") || !strings.Contains(b.asked[0], "fragmentType=c8y_LogfileRequest") {
		t.Errorf("asked %q", b.asked)
	}
	// only the id of the address is used
	press(m, "enter")
	wantText(t, m, "line one", "ERROR two", "of Pump 1, requested", "w save")
	lacksText(t, m, "e edit")
	press(m, "e")
	if m.popup != filePopup {
		t.Error("e closed the file")
	}
	press(m, "esc down enter")
	wantText(t, m, "The request for mosquitto failed: no such log")
	press(m, "down enter")
	wantText(t, m, "did not send software-management yet", "pending")
	wantRan(t, b)
}

func TestLogSource(t *testing.T) {
	for address, want := range map[string]string{
		"https://t.example.com/event/events/12/binaries": "12 true",
		"http://x/inventory/binaries/34":                 "34 false",
		"/inventory/binaries/34":                         "34 false",
		"https://x/event/events/12":                      "",
		"https://x/inventory/binaries/34/binaries":       "",
		"https://x/inventory/binaries/-34":               "",
		"https://x/inventory/managedObjects/34":          "",
		"https://x/inventory/binaries/a%2F..%2Fb":        "",
	} {
		id, ofEvent, problem := logSource(Item{Status: "SUCCESSFUL", Doc: []byte(`{"c8y_LogfileRequest":{"file":"` + address + `"}}`)})
		got := ""
		if problem == "" {
			got = id + " false"
			if ofEvent {
				got = id + " true"
			}
		}
		if got != want {
			t.Errorf("%s: got %q, want %q", address, got, want)
		}
	}
}

func TestGetALogFile(t *testing.T) {
	b, m := startLogs(t, "dev")
	press(m, "down g")
	wantText(t, m, "Get a log file from Pump 1", "mosquitto", "last 24 hours", "1000")
	press(m, "enter")
	if len(b.ran) != 1 || !strings.HasPrefix(b.ran[0], `operations create --device 101 --data {"description":"Get the log file mosquitto","c8y_LogfileRequest":{"logFile":"mosquitto","dateFrom":"`) ||
		!strings.Contains(b.ran[0], `"searchText":"","maximumLines":1000}}`) {
		t.Errorf("ran %q", b.ran)
	}
}

func TestGetTheSameLogAgain(t *testing.T) {
	b, m := startLogs(t, "dev")
	press(m, "t")
	from := m.now().Local().Add(-60 * 60 * 1e9).Format(logTime)
	wantRan(t, b, `operations create --device 101 --data {"description":"Get the log file tedge-agent","c8y_LogfileRequest":{"logFile":"tedge-agent","dateFrom":"`+
		from+`","dateTo":"`+m.now().Local().Format(logTime)+`","searchText":"ERROR","maximumLines":50}} --output json --compact --force`)
}

func TestSaveALog(t *testing.T) {
	b, m := startLogs(t, "prod")
	folder := t.TempDir()
	// a log which was read is written directly
	path := filepath.Join(folder, "agent.log")
	press(m, "enter w")
	wantText(t, m, "Save tedge-agent", "tedge-agent-2026")
	typeText(m, path)
	press(m, "enter")
	wantText(t, m, "Saved 19 B to")
	wantRan(t, b)
	data, err := os.ReadFile(path)
	info, _ := os.Stat(path)
	if err != nil || string(data) != b.files["77"] || info.Mode().Perm() != 0o600 {
		t.Errorf("%q %v", data, err)
	}
	press(m, "w")
	typeText(m, path)
	press(m, "enter")
	wantText(t, m, "a file or folder with this name already")
	// one which was not read is saved by c8y
	other := filepath.Join(folder, "other.log")
	typeText(m, other)
	press(m, "enter")
	wantRan(t, b, "events downloadBinary --id 77 --outputFileRaw "+other)
}

func TestLogsInAReadOnlySession(t *testing.T) {
	b, m := startLogs(t, "prod")
	lacksText(t, m, "g get")
	wantText(t, m, "enter show", "w save")
	press(m, "g")
	wantText(t, m, "Read-only session")
	wantRan(t, b)
}

func TestDeviceWithoutLogs(t *testing.T) {
	_, m := startDevices(t, "dev")
	m.backend.(*fakeBackend).answers = map[string]string{"/devicecontrol/operations": `{"operations":[]}`}
	press(m, "enter 9")
	wantText(t, m, "the device does not list its logs", "g get")
	press(m, "g")
	wantText(t, m, "Get a log file from Pump 1", "name of the log")
}

func TestFileUsesTheWidthForLongLines(t *testing.T) {
	_, m := startDevices(t, "dev")
	m.popup, m.file.text = filePopup, []byte("short\n")
	if wide := m.popupWidth(); wide != 100 {
		t.Error(wide)
	}
	m.file.text = []byte("short\n" + strings.Repeat("x", 110) + "\n")
	if wide := m.popupWidth(); wide != 117 {
		t.Error(wide)
	}
	m.file.text = []byte(strings.Repeat("x", 500))
	if wide := m.popupWidth(); wide != m.width-4 {
		t.Error(wide)
	}
}
