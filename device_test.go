package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func sampleDocs() map[string]string {
	docs := map[string]string{
		"900":  `{"id":"900","name":"Berlin","type":"c8y_DeviceGroup","c8y_IsDeviceGroup":{},"floor":3}`,
		"901":  `{"id":"901","name":"Oslo","type":"c8y_DeviceGroup","c8y_IsDeviceGroup":{}}`,
		"adoe": `{"id":"adoe","userName":"adoe","firstName":"Alex","enabled":true,"roles":{"references":[]}}`,
	}
	for i, name := range []string{"Pump 1", "Pump 2", "Valve 3"} {
		id := fmt.Sprint(101 + i)
		state := []string{"AVAILABLE", "UNAVAILABLE", "AVAILABLE"}[i]
		docs[id] = fmt.Sprintf(`{"id":"%s","name":"%s","type":"demo","in":"90%d","lastUpdated":"2026-12-28T10:00:00Z",`+
			`"c8y_Availability":{"status":"%s"},"c8y_ActiveAlarmsStatus":{"critical":%d,"major":0},"c8y_Hardware":{"serialNumber":"SN-%d"},`+
			`"c8y_SupportedOperations":["c8y_Restart","c8y_Command"],"big":12345678901234567,"limits":{"low":1.50,"high":3}}`, id, name, i%2, state, i, i)
	}
	return docs
}

func startDevices(t *testing.T, mode string) (*fakeBackend, *model) {
	t.Helper()
	b := newFake()
	b.docs = sampleDocs()
	b.operations = map[string]string{}
	m := start(b, mode)
	now := time.Date(2026, 12, 28, 10, 30, 0, 0, time.UTC)
	m.now = func() time.Time { return now }
	press(m, "1")
	return b, m
}

// editor answers with a changed text instead of opening an editor
func editor(m *model, change func(string) string) *[]string {
	var seen []string
	m.openEditor = func(d draft) tea.Cmd {
		seen = append(seen, string(d.text))
		return func() tea.Msg { return editedMsg{draft: d, text: []byte(change(string(d.text)))} }
	}
	return &seen
}

func replace(old, now string) func(string) string {
	return func(s string) string { return strings.ReplaceAll(s, old, now) }
}

func lacksText(t *testing.T, m *model, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if strings.Contains(screenText(m), part) {
			t.Errorf("%q is on the screen:\n%s", part, screenText(m))
		}
	}
}

func TestQuery(t *testing.T) {
	for _, tc := range []struct {
		q    Query
		want string
	}{
		{Query{List: devicesList}, "$orderby=name"},
		{Query{List: deviceGroupsList}, "$filter=(has(c8y_IsDeviceGroup)) $orderby=name"},
		{Query{List: deviceGroupsList, Text: "o'neil"}, "$filter=(has(c8y_IsDeviceGroup) and (name eq '*o''neil*' or type eq '*o''neil*')) $orderby=name"},
		{Query{List: devicesList, Text: "12", In: "900"},
			"$filter=(bygroupid(900) and (name eq '*12*' or type eq '*12*' or c8y_Hardware.serialNumber eq '*12*' or _id eq '12')) $orderby=name"},
	} {
		if got := tc.q.String(); got != tc.want {
			t.Errorf("got  %s\nwant %s", got, tc.want)
		}
	}
}

func TestDevicesAreSearchedOnTheServer(t *testing.T) {
	b, m := startDevices(t, "dev")
	wantText(t, m, "Devices 3", "● Pump 1", "○ Pump 2", "1 critical", "2 critical", "Serial", "SN-0")
	press(m, "space / v a l enter")
	wantText(t, m, "● Valve 3", "1 selected, 1 not shown")
	lacksText(t, m, "Pump 2")
	if q := b.finds[len(b.finds)-1]; q.Text != "val" || q.Page != 1 {
		t.Errorf("%+v", q)
	}
	// the marked device is still the one to change, though it is not in the list
	press(m, "s")
	wantText(t, m, "Shell command on Pump 1")
	press(m, "esc esc tab")
	wantText(t, m, "Groups 2", "Berlin", "DeviceGroup")
	press(m, "enter")
	wantText(t, m, "group Berlin ✕", "Pump 1", "Valve 3")
	lacksText(t, m, "Pump 2")
	press(m, "esc") // back to the groups
	wantText(t, m, "Groups 2", "▌  · Berlin")
	press(m, "shift+tab")
	wantText(t, m, "Pump 2")
	b.noFind = errors.New("no access")
	press(m, "r")
	wantText(t, m, "Could not load the devices: no access", "Pump 2")
}

func TestMorePagesAreReadAtTheEnd(t *testing.T) {
	b, m := startDevices(t, "dev")
	for i := range 250 {
		id := fmt.Sprint(2000 + i)
		b.docs[id] = fmt.Sprintf(`{"id":"%s","name":"Unit %d"}`, id, i)
	}
	press(m, "r")
	wantText(t, m, "Devices 100+")
	press(m, "end")
	wantText(t, m, "Devices 200+")
	press(m, "end end")
	wantText(t, m, "Devices 253", "Unit 249")
	n := len(b.finds)
	press(m, "end up r")
	if q := b.finds[n:]; len(q) != 1 || q[0].Size != 300 {
		t.Errorf("%+v", q)
	}
	if row := m.page().shown[m.page().cursor]; row.Title != "Unit 248" {
		t.Errorf("the cursor moved to %s", row.Title)
	}
}

func TestLateAnswersOfASearchAreIgnored(t *testing.T) {
	_, m := startDevices(t, "dev")
	press(m, "/")
	first := send(m, "p")
	second := send(m, "x")
	drain(m, second)
	drain(m, first)
	wantText(t, m, "No device matches")
}

// Without this, enter would open the device at the cursor before the search
func TestKeysWaitForTheSearch(t *testing.T) {
	b, m := startDevices(t, "dev")
	_ = send(m, "/")
	_ = send(m, "v")
	search := send(m, "enter")
	_ = send(m, "s")
	_ = send(m, "l")
	_ = send(m, "s")
	wantText(t, m, "╭─ Devices")
	lacksText(t, m, "Shell command")
	drain(m, search)
	wantText(t, m, "Shell command on Valve 3", "$ ls")
	press(m, "esc esc")
	// after enter, the keys are for the page
	_ = send(m, "/")
	_ = send(m, "v")
	search = send(m, "enter")
	for _, key := range []string{"enter", "9", "/", "q", "1"} {
		_ = send(m, key)
	}
	drain(m, search)
	wantText(t, m, "╭─ Valve 3", "/ q1▏")
	press(m, "esc esc esc")
	// nothing happens if the search finds nothing or fails
	for _, err := range []error{nil, errors.New("no access")} {
		b.noFind = err
		_ = send(m, "/")
		_ = send(m, "x")
		search = send(m, "enter")
		_ = send(m, "e")
		drain(m, search)
		if m.popup != noPopup || m.focus != onList || len(m.early) > 0 {
			t.Error("the key was used")
		}
		b.noFind = nil
		press(m, "esc")
	}
}

func TestDevicePage(t *testing.T) {
	b, m := startDevices(t, "dev")
	at := time.Date(2026, 12, 28, 10, 25, 0, 0, time.UTC)
	b.activity = Activity{
		Alarms: []Item{{ID: "1", Title: "Too hot", Severity: "MAJOR", Status: "ACTIVE", Time: at, Doc: []byte(`{"id":"1","text":"Too hot"}`)}},
		Operations: []Item{{ID: "2", Title: "$ ls", Status: "SUCCESSFUL", Time: at,
			Doc: []byte(`{"id":"2","c8y_Command":{"text":"ls","result":"one\ntwo\u001b[2J\n"}}`)}},
	}
	press(m, "enter")
	wantText(t, m, "╭─ Pump 1", "Overview", "Alarms 1", "Operations 1", "Too hot", "5 min ago", "$ ls")
	press(m, "tab enter")
	wantText(t, m, `text: "Too hot"`)
	press(m, "esc tab enter")
	wantText(t, m, "Output", "    one", "    two")
	press(m, "esc 9 end")
	wantText(t, m, `big: 12345678901234567`)
	press(m, "esc")
	wantText(t, m, "╭─ Devices")
	if len(b.ran) > 0 {
		t.Error(b.ran)
	}
}

func TestEditJSON(t *testing.T) {
	b, m := startDevices(t, "dev")
	seen := editor(m, func(s string) string {
		s = strings.Replace(s, `"Pump 1"`, `"Pump A"`, 1)
		return strings.Replace(s, `"low": 1.50`, `"low": 2.50`, 1)
	})
	press(m, "e")
	if text := (*seen)[0]; strings.Contains(text, "lastUpdated") || strings.Contains(text, `"id"`) || strings.Contains(text, "c8y_Availability") ||
		!strings.Contains(text, "12345678901234567") {
		t.Error(text)
	}
	wantText(t, m, "Change the JSON of Pump 1?", `− "name": "Pump 1"`, `+ "name": "Pump A"`, `−   "low": 1.50`, `+   "low": 2.50`)
	lacksText(t, m, "big", "in the meantime")
	press(m, "enter") // Cancel has the focus
	wantRan(t, b)
	press(m, "e y")
	wantRan(t, b, `inventory update --id 101 --data {"name":"Pump A","limits":{"low":2.50,"high":3}} --force`)
	wantText(t, m, "✓ Changed the JSON of Pump 1", "● Pump A")
	press(m, "u")
	wantText(t, m, "Undo: change the JSON of", `+ "name": "Pump 1"`)
	press(m, "y")
	if len(b.ran) != 2 || !strings.Contains(b.docs["101"], `"low":1.50`) {
		t.Error(b.ran, b.docs["101"])
	}
	press(m, "u")
	wantText(t, m, "Nothing to undo")
}

func TestRemovedFieldsAreSentAsNull(t *testing.T) {
	b, m := startDevices(t, "dev")
	editor(m, replace("\"big\": 12345678901234567,\n", ""))
	press(m, "e y")
	wantRan(t, b, `inventory update --id 101 --data {"big":null} --force`)
	wantText(t, m, "✓ Changed")
	press(m, "u y")
	if !strings.Contains(b.docs["101"], `"big":12345678901234567`) {
		t.Error(b.docs["101"])
	}
}

func TestEditWarnsAboutChangesOfOthers(t *testing.T) {
	b, m := startDevices(t, "dev")
	editor(m, func(s string) string {
		b.docs["101"] = strings.Replace(b.docs["101"], "Pump 1", "Other", 1)
		b.docs["101"] = strings.Replace(b.docs["101"], `"high":3`, `"high":9`, 1)
		return strings.Replace(s, "Pump 1", "Mine", 1)
	})
	press(m, "e")
	wantText(t, m, "in the meantime: name", `− "name": "Other"`)
	press(m, "y")
	// the other change is kept
	if !strings.Contains(b.docs["101"], `"high":9`) || !strings.Contains(b.docs["101"], "Mine") {
		t.Error(b.docs["101"])
	}
}

func TestEditProblems(t *testing.T) {
	b, m := startDevices(t, "dev")
	seen := editor(m, func(s string) string { return s })
	press(m, "e")
	wantText(t, m, "Nothing was changed")
	// a text which is not JSON is not lost
	editor(m, replace(`"Pump 1"`, `"Pump 1`))
	press(m, "e")
	wantText(t, m, "This text can't be used", "Your text is kept")
	seen = editor(m, replace(`"Pump 1`, `"Pump 7"`))
	press(m, "e")
	if !strings.Contains((*seen)[0], `"Pump 1,`) {
		t.Error((*seen)[0])
	}
	wantText(t, m, `+ "name": "Pump 7"`)
	press(m, "esc")
	for text, want := range map[string]string{`[]`: "must be a JSON object", `{"id":"5"}`: "can't be changed here",
		`{"a":1,"a":2}`: "there twice", `{} {}`: "after the JSON object"} {
		editor(m, func(string) string { return text })
		press(m, "e")
		wantText(t, m, want)
		press(m, "esc")
	}
	m.openEditor = func(d draft) tea.Cmd {
		return func() tea.Msg { return editedMsg{draft: d, err: errors.New("no editor")} }
	}
	press(m, "e")
	wantText(t, m, "Could not edit: no editor")
	b.broken["101"] = true
	editor(m, replace("Pump 1", "X"))
	press(m, "e y c")
	wantText(t, m, "Different from what was sent: name")
	wantRan(t, b, `inventory update --id 101 --data {"name":"X"} --force`)
}

func TestEditGroupAndUser(t *testing.T) {
	b, m := startDevices(t, "dev")
	editor(m, replace("3", "4"))
	press(m, "tab e y")
	wantRan(t, b, `inventory update --id 900 --data {"floor":4} --force`)
	b.ran = nil
	seen := editor(m, replace("true", "false"))
	press(m, "3 v")
	wantText(t, m, `userName: "adoe"`)
	press(m, "e")
	if strings.Contains((*seen)[0], "roles") || strings.Contains((*seen)[0], "userName") {
		t.Error((*seen)[0])
	}
	wantText(t, m, "adoe is the user of this session")
	press(m, "y")
	wantRan(t, b, `users update --id adoe --data {"enabled":false} --force`)
}

func TestShellCommand(t *testing.T) {
	b, m := startDevices(t, "dev")
	b.operations["op101"] = `{"status":"SUCCESSFUL","c8y_Command":{"text":"ls","result":"one\ntwo\n"}}`
	b.operations["op102"] = `{"status":"FAILED","failureReason":"code=127"}`
	press(m, "s l s space - l")
	wantText(t, m, "enter send")
	press(m, "enter") // one device: no question
	wantRan(t, b, `operations create --device 101 --data {"description":"Shell command: ls -l","c8y_Command":{"text":"ls -l"}} --output json --compact --force`)
	lacksText(t, m, "u undo")
	wantText(t, m, "╭─ $ ls -l", "✓ Pump 1  successful", "one", "two")
	b.ran = nil
	press(m, "esc space space s")
	wantText(t, m, "Shell command on 2 devices", "1 of 2 devices are not available now", "enter review")
	press(m, "i d enter")
	wantText(t, m, "Run this shell command on 2 devices?", "$ id")
	wantRan(t, b)
	press(m, "y")
	wantRan(t, b, `operations create --device - --data {"description":"Shell command: id","c8y_Command":{"text":"id"}} --output json --compact --force < 101 102`)
	wantText(t, m, "✕ Pump 2  failed", "code=127")
	press(m, "esc c")
	wantText(t, m, `✕ Send "$ id" to 2 devices`)
	press(m, "esc u")
	wantText(t, m, "Nothing to undo")
}

func TestOperationIsNotCreatedForAllDevices(t *testing.T) {
	b, m := startDevices(t, "dev")
	b.operations["op101"] = `{"status":"SUCCESSFUL"}`
	b.broken["102"] = true
	press(m, "space space o down enter")
	wantText(t, m, `Send "Restart" to 2 devices?`)
	press(m, "y")
	wantText(t, m, "Not sent to 1 device")
	press(m, "esc c")
	wantText(t, m, "Not sent: Pump 2", "102 is broken", "as one could have been created")
	b.ran = nil
	press(m, "r")
	wantText(t, m, `Send "Restart" to Pump 2?`)
	press(m, "y")
	wantRan(t, b, `operations create --device 102 --data {"description":"Restart device","c8y_Restart":{}} --output json --compact --force`)
}

func TestOwnOperation(t *testing.T) {
	b, m := startDevices(t, "dev")
	b.operations["op101"] = `{"status":"SUCCESSFUL"}`
	editor(m, func(string) string { return `{"description":"Hi","deviceId":"5","c8y_Own":{"a":1.0}}` })
	press(m, "o o w n enter")
	wantText(t, m, "can't be used", "deviceId")
	editor(m, func(string) string { return `{"description":"Hi","c8y_Own":{"a":1.0}}` })
	press(m, "e")
	wantText(t, m, `Send "Hi" to Pump 1?`, `+     "a": 1.0`, "does not list c8y_Own as a supported operation")
	press(m, "y")
	wantRan(t, b, `operations create --device 101 --data {"description":"Hi","c8y_Own":{"a":1.0}} --output json --compact --force`)
}

func TestSlowOperationIsFollowedInTheBackground(t *testing.T) {
	b, m := startDevices(t, "dev")
	b.operations["op101"] = `{"status":"PENDING"}`
	now := m.now()
	m.now = func() time.Time { return now }
	press(m, "s l s")
	_, poll := m.Update(send(m, "enter")())
	wantText(t, m, "Pump 1  pending", "Waiting for the result")
	_ = send(m, "esc") // the work goes on
	b.operations["op101"] = `{"status":"SUCCESSFUL","c8y_Command":{"result":"done"}}`
	drain(m, poll)
	wantText(t, m, "✓ $ ls: successful on 1 device")
	// a device which never answers is not asked for ever
	b.operations["op101"] = `{"status":"PENDING"}`
	press(m, "s l s")
	_, poll = m.Update(send(m, "enter")())
	now = now.Add(followTime + time.Second)
	drain(m, poll)
	wantText(t, m, "The status is no longer read")
}

func TestReadOnlyDevices(t *testing.T) {
	b, m := startDevices(t, "prod")
	for _, key := range []string{"s", "o", "e", "enter s", "enter o", "enter e"} {
		press(m, key)
		wantText(t, m, "Read-only session (mode prod)")
		press(m, "esc")
	}
	press(m, "enter 9")
	wantText(t, m, `name: "Pump 1"`)
	wantRan(t, b)
}

func TestDryRunOfAnOperation(t *testing.T) {
	b, m := startDevices(t, "dev")
	m.session.Dry = true
	b.broken["101"] = true // no output
	press(m, "o down enter y")
	wantText(t, m, "Dry run, nothing was sent")
}

func TestLinksAreTheLastPartOfTheJSON(t *testing.T) {
	got := string(linksLast([]byte(`{"assetParents":{"a":1.50},"self":"x","b":2,"childDevices":{},"a":12345678901234567}`)))
	if want := `{"b":2,"a":12345678901234567,"assetParents":{"a":1.50},"self":"x","childDevices":{}}`; got != want {
		t.Error(got)
	}
}

func TestDiff(t *testing.T) {
	got := diff("a\nb\nc\nd\ne\nf\ng\nh", "a\nB\nc\nd\ne\nf\ng\nH")
	want := []string{" a", "-b", "+B", " c", " d", " ...", " f", " g", "-h", "+H"}
	if !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	if got := diff("", "a"); !slices.Equal(got, []string{"+a"}) {
		t.Errorf("%q", got)
	}
}

func TestSameJSON(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		same bool
	}{
		{`{"a":1,"b":[1.10]}`, `{"b":[1.1],"a":1.0}`, true},
		{`12345678901234567`, `12345678901234568`, false},
		{`1e2`, `100`, true},
		{`1e999999999`, `1e999999998`, false},
		{`"a"`, `"b"`, false}, {`null`, `0`, false},
	} {
		if got := sameJSON([]byte(tc.a), []byte(tc.b)); got != tc.same {
			t.Errorf("%s %s: %v", tc.a, tc.b, got)
		}
	}
}

func TestEditorCommand(t *testing.T) {
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", `sh -c 'printf changed > "$0"'`)
	path := t.TempDir() + "/a b.json"
	if err := editorCommand(path).Run(); err != nil {
		t.Fatal(err)
	}
	if text, _ := os.ReadFile(path); string(text) != "changed" {
		t.Errorf("%q", text)
	}
}
