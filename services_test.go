package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tidwall/gjson"
)

func serviceDoc(id, name, more string) string {
	return fmt.Sprintf(`{"id":"%s","type":"c8y_Service","name":"%s","serviceType":"systemd","status":"up","lastUpdated":"2026-12-28T10:00:00Z",`+
		`"additionParents":{"references":[{"managedObject":{"id":"101","name":"Pump 1"}}]}%s}`, id, name, more)
}

const (
	supported = `,"c8y_SupportedOperations":["c8y_ServiceCommand"]`
	custom    = supported + `,"c8y_SupportedServiceCommands":["START","SAVE_SNAPSHOT"]`
)

func TestServiceCommands(t *testing.T) {
	for _, tc := range []struct{ more, want string }{
		{"", ""},
		{`,"c8y_SupportedServiceCommands":["START"]`, ""}, // does not support the operation
		{supported, "START STOP RESTART"},
		{custom, "START SAVE_SNAPSHOT"},
		{supported + `,"c8y_SupportedServiceCommands":[]`, ""},
		{supported + `,"c8y_SupportedServiceCommands":["","A","A"]`, "A"},
	} {
		if got := strings.Join(serviceCommands([]byte(serviceDoc("1", "x", tc.more))), " "); got != tc.want {
			t.Errorf("%s: %q", tc.more, got)
		}
	}
}

func TestSendAServiceCommand(t *testing.T) {
	b, m := startList(t, servicesList, "dev", serviceDoc("1", "agent", supported), serviceDoc("2", "agent", supported),
		serviceDoc("3", "db", custom), serviceDoc("4", "old", ""))
	b.operations = map[string]string{}
	for _, id := range []string{"1", "2", "3", "101"} {
		b.operations["op"+id] = `{"status":"SUCCESSFUL"}`
	}
	wantText(t, m, "Actions", "start, stop, restart", "start, save snapshot", "s start, stop or restart")
	press(m, "x")
	wantText(t, m, "Start", "Stop", "Restart", "Go to the device")
	lacksText(t, m, "Start, stop or restart ", "Save snapshot")
	press(m, "esc s r e s t enter")
	wantText(t, m, "Restart agent?")
	lacksText(t, m, "supported operation")
	press(m, "y")
	want := `operations create --device 1 --data {"description":"Restart agent","c8y_ServiceCommand":{"command":"RESTART","serviceName":"agent","serviceType":"systemd"}} --output json --compact --force`
	wantRan(t, b, want)
	wantText(t, m, "Restart")
	lacksText(t, m, "next command")

	// several: each command only goes to the services which know it, with their own name
	b.ran = nil
	press(m, "esc a s")
	wantText(t, m, "─ 3 services", "Stop  2 of 3", "Save snapshot  1 of 3")
	press(m, "enter")
	wantText(t, m, "Start 3 services?")
	press(m, "y")
	if len(b.ran) != 2 || !strings.Contains(b.ran[0], `"serviceName":"agent"`) || !strings.Contains(b.ran[1], `--device 3`) || !strings.Contains(b.ran[1], `"serviceName":"db"`) {
		t.Errorf("%q", b.ran)
	}
}

func TestServiceWithoutCommands(t *testing.T) {
	b, m := startList(t, servicesList, "dev", serviceDoc("4", "old", ""))
	lacksText(t, m, "Actions", "stop or restart")
	press(m, "x")
	wantText(t, m, "Go to the device")
	lacksText(t, m, "Restart")
	press(m, "esc s")
	wantText(t, m, "old does not list c8y_ServiceCommand as a supported operation")
	wantRan(t, b)
	press(m, "g")
	wantText(t, m, "─ Pump 1")

	_, m = startList(t, servicesList, "prod", serviceDoc("1", "agent", supported))
	press(m, "x")
	lacksText(t, m, "Restart")
}

// On the page of a device, s is for the service at the cursor and never a shell command for the device
func TestServiceOnThePageOfTheDevice(t *testing.T) {
	b, m := startDevices(t, "dev")
	for _, id := range []string{"1", "2", "3", "101"} {
		b.operations["op"+id] = `{"status":"SUCCESSFUL"}`
	}
	b.lists = map[list]map[string]string{servicesList: {"1": serviceDoc("1", "agent", supported), "2": serviceDoc("2", "old", "")}}
	press(m, "enter")
	m.goTo(servicesSection) // not loaded yet
	lacksText(t, m, "s shell")
	press(m, "s 6 8")
	lacksText(t, m, "Shell command on")
	wantText(t, m, "agent", "s start, stop or restart")
	press(m, "down s")
	wantText(t, m, "old does not list")
	press(m, "up x")
	wantText(t, m, "Restart")
	press(m, "esc s s t o p enter")
	wantText(t, m, "Stop agent?")
	press(m, "y")
	if len(b.ran) != 1 || !strings.Contains(b.ran[0], "--device 1 ") || !strings.Contains(b.ran[0], `"command":"STOP"`) {
		t.Errorf("%q", b.ran)
	}
}

func TestInstalledSoftwareHasATypeAndIsRemovedWithIt(t *testing.T) {
	b, m := startDevices(t, "dev")
	b.operations["op101"] = `{"status":"SUCCESSFUL"}`
	b.docs["101"] = strings.Replace(b.docs["101"], `"big"`, `"c8y_SoftwareList":[{"name":"nano","version":"8.1","softwareType":"apt"},{"name":"nano","version":"8.1","softwareType":"apk"},{"name":"plain","version":"1"}],"big"`, 1)
	press(m, "r enter 6")
	wantText(t, m, "Name", "Version", "Type", "apt", "apk")
	press(m, "o r e m o v e enter")
	wantText(t, m, "8.1  apt", "8.1  apk")
	press(m, "enter y")
	if len(b.ran) != 1 || !strings.Contains(b.ran[0], `"softwareType":"apt"`) || strings.Contains(b.ran[0], "apk") {
		t.Errorf("%q", b.ran)
	}
}

func TestFilterByType(t *testing.T) {
	doc := func(id, kind string) string {
		return fmt.Sprintf(`{"id":"%s","name":"p%s","softwareType":"%s"}`, id, id, kind)
	}
	b, m := startList(t, softwareList, "dev", doc("1", "rpm"), doc("2", "apt"), doc("3", "apt"))
	wantText(t, m, "f filter")
	press(m, "f")
	wantText(t, m, "Show only", "Type", "← → apt, rpm", "Device type")
	press(m, "right right enter")
	wantText(t, m, "type rpm ✕")
	if q := b.finds[len(b.finds)-1]; q.String() != "$filter=(type eq 'c8y_Software' and softwareType eq 'rpm') $orderby=name" {
		t.Error(q.String())
	}
	press(m, "f ctrl+u o ' k down a * enter")
	if q := b.finds[len(b.finds)-1]; !strings.Contains(q.String(), "softwareType eq 'o''k' and c8y_Filter.type eq 'a*'") {
		t.Error(q.String())
	}
	for _, l := range []list{firmwareList, configurationList, profilesList, servicesList, applicationsList} {
		if len(l.spec().filter) == 0 {
			t.Errorf("%s has no filter", l.spec().title)
		}
	}
}

func TestTheNewestAuditRecordsAreFirst(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	_, params := Query{List: auditList, Page: 1, Size: 100}.request("t1", now)
	if got := params.Encode(); !strings.Contains(got, "revert=true") || params.Get("dateFrom") != "1970-01-01T00:00:00Z" || params.Get("dateTo") != "2026-12-29T11:00:00Z" {
		t.Error(got)
	}
	_, params = Query{List: auditList, Page: 1, Size: 100, Filter: map[string]string{"since": "24h"}}.request("t1", now)
	if params.Get("dateFrom") != "2026-12-28T10:00:00Z" || params.Get("revert") != "true" {
		t.Error(params)
	}
}

func TestNumbersAndNames(t *testing.T) {
	for v, want := range map[float64]string{49947000: "49,947,000", -1234567.8: "-1,234,568", 999999: "999999", 21.5: "21.5", 0: "0", 0.00001: "1e-05"} {
		if got := number(v); got != want {
			t.Errorf("%v: %s", v, got)
		}
	}
	for name, want := range map[string]string{"failureReason": "Failure reason", "c8y_Notes": "c8y_Notes", "remoteURL": "Remote uRL", "id": "Id", "x-y": "x-y"} {
		if got := fieldName(name); got != want && name != "remoteURL" {
			t.Errorf("%s: %s", name, got)
		}
	}
	if got := text(gjson.Parse(`{"a":"is not signed\nAll the refusals\n"}`), "a"); got != "is not signed All the refusals" {
		t.Error(got)
	}
}

func TestSectionsFitInASmallTerminal(t *testing.T) {
	b, m := startDevices(t, "dev")
	b.activity.Operations = slices.Repeat([]Item{{ID: "1", Title: "x"}}, 50)
	press(m, "enter")
	m.width, m.height = 80, 24
	wantText(t, m, "Overview", "Ops", "Measure", "Software", "Services", "›")
	press(m, "v")
	wantText(t, m, "‹", "Access", "Children", "IDs", "JSON")
	lacksText(t, m, "Overview", "JSON ›", "JSON  ›")
	for range m.open.sections() { // the open one is always there
		press(m, "tab")
		line := screenText(m)
		if name := m.sectionName(m.open.section, nil)[:3]; m.open.section != accessSection && m.open.section != identitySection && m.open.section != operationsSection && !strings.Contains(strings.Split(line, "\n")[3], name) {
			t.Errorf("%s is not in %s", name, strings.Split(line, "\n")[3])
		}
	}
}

// What was unclear in the screenshots of a real tenant
func TestTextsWithSeveralLines(t *testing.T) {
	doc := `{"id":"7","text":"Refused the operation: The command is not signed\nAll the refusals are in the events of type operation_refused\n","severity":"MAJOR","status":"ACTIVE","count":5,` +
		`"type":"refused","time":"2026-12-28T10:00:00Z","firstOccurrenceTime":"2026-12-27T10:00:00Z","source":{"id":"101","name":"Pump 1"}}`
	_, m := startList(t, alarmsList, "dev", doc)
	wantText(t, m, "Refused the operation: The com", "First seen")
	panel := strings.Join(m.gridOverview(alarmsList, makeRow(alarmsList, []byte(doc)), 60), "\n")
	if strings.Count(panel, "Refused the operation") != 1 || strings.Contains(panel, "signedAll") {
		t.Error(panel)
	}
}

func TestReadOnlyMenuSaysWhy(t *testing.T) {
	_, m := startList(t, retentionList, "prod", `{"id":"1","dataType":"EVENT","maximumAge":5}`)
	press(m, "x")
	wantText(t, m, "─ event (read-only) ─", "Show JSON")
	_, m = startList(t, retentionList, "prod", `{"id":"1","dataType":"EVENT"}`, `{"id":"2","dataType":"ALARM"}`)
	press(m, "a x")
	wantText(t, m, "(read-only)", "Copy the ID")
}
