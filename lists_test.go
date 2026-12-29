package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/tidwall/gjson"
)

// startList opens one of the lists which are only described by a listSpec
func startList(t *testing.T, l list, mode string, docs ...string) (*fakeBackend, *model) {
	t.Helper()
	b := newFake()
	b.docs = sampleDocs()
	b.lists = map[list]map[string]string{l: {}}
	for _, doc := range docs {
		b.lists[l][makeRow(l, []byte(doc)).ID] = doc
	}
	m := start(b, mode)
	drain(m, m.show(l))
	return b, m
}

func alarmDocs(n int) []string {
	var docs []string
	for i := range n {
		docs = append(docs, fmt.Sprintf(`{"id":"%d","text":"Too hot %d","severity":"%s","status":"ACTIVE","count":%d,"type":"demo_Heat","time":"%s","source":{"id":"101","name":"Pump 1"}}`,
			1000+i, i, []string{"CRITICAL", "MAJOR", "MINOR"}[i%3], i%3+1, time.Now().Add(-time.Duration(i+3)*time.Minute).Format(time.RFC3339)))
	}
	return docs
}

func TestAlarms(t *testing.T) {
	b, m := startList(t, alarmsList, "dev", alarmDocs(3)...)
	wantText(t, m, "Alarms 3", "! Too hot 0", "Pump 1", "critical", "active", "status open ✕", "m acknowledge", "l clear")
	press(m, "a m")
	wantText(t, m, "Acknowledge 3 alarms?")
	press(m, "y")
	wantRan(t, b, "alarms update --id - --status ACKNOWLEDGED --force < 1000 1001 1002")
	wantText(t, m, "✓ Acknowledged 3 alarms", "  ack ", "ACKNOWLEDGED", "u to undo")
	b.ran = nil
	press(m, "u")
	wantText(t, m, "Undo: set 3 alarms to active?")
	press(m, "y")
	wantRan(t, b, "alarms update --id - --status ACTIVE --force < 1000 1001 1002")
	b.ran = nil
	press(m, "l y")
	wantRan(t, b, "alarms update --id 1000 --status CLEARED --force")
	// a change which is there already is left out
	press(m, "a m")
	wantText(t, m, "Acknowledge 3 alarms?")
	press(m, "esc l")
	wantText(t, m, "Clear 2 alarms?") // the fake backend also returns cleared alarms
}

func TestDeviceOfAnAlarm(t *testing.T) {
	_, m := startList(t, alarmsList, "dev", alarmDocs(1)...)
	press(m, "g")
	wantText(t, m, "╭─ Pump 1", "● available")
	press(m, "esc")
	wantText(t, m, "╭─ Alarms")
}

// Many rows are changed in parts, and only the ones which failed can be tried again
func TestBulkChangeInParts(t *testing.T) {
	b, m := startList(t, alarmsList, "dev", alarmDocs(130)...)
	wantText(t, m, "Alarms 100+")
	press(m, "a")
	wantText(t, m, "Selected the 100 which are loaded. A selects all matches")
	press(m, "A")
	wantText(t, m, "Selected all 130 alarms", "130 selected")
	b.broken["1007"], b.broken["1120"] = true, true
	press(m, "l y")
	if len(b.ran) != 3 {
		t.Fatalf("%d commands: %q", len(b.ran), b.ran)
	}
	wantText(t, m, "Not everything was changed")
	press(m, "c")
	wantText(t, m, "✕ Clear 130 alarms", "Not changed: Too hot 120, Too hot 7", "1007 is broken", "1120 is broken", "r try again")
	b.ran, b.broken = nil, map[string]bool{}
	press(m, "r")
	wantText(t, m, "Clear 2 alarms?")
	press(m, "y")
	wantRan(t, b, "alarms update --id - --status CLEARED --force < 1120 1007")
	// undo of the retry only has its own rows, then the first change has the others
	b.ran = nil
	press(m, "u y u")
	wantText(t, m, "Undo: set 128 alarms to active?")
}

func TestStopDuringABulkChange(t *testing.T) {
	b, m := startList(t, alarmsList, "dev", alarmDocs(100)...)
	press(m, "a l")
	running := send(m, "y")
	wantText(t, m, "0 of 100", "Clear 100 alarms")
	press(m, "c x")
	drain(m, running)
	if len(b.ran) != 1 {
		t.Fatalf("%q", b.ran)
	}
	wantText(t, m, "✕ Clear 100 alarms", "Stopped before 50 alarms", "r try again")
}

func TestManyRowsAreOnlyDeletedAfterTyping(t *testing.T) {
	var docs []string
	for i := range 12 {
		docs = append(docs, fmt.Sprintf(`{"id":"%d","text":"Door %d","type":"door","time":"2026-01-01T00:00:00Z","source":{"id":"101"}}`, 100+i, i))
	}
	b, m := startList(t, eventsList, "dev", docs...)
	press(m, "a D")
	wantText(t, m, "Delete 12 events?", "This can't be undone.", "Type 12 to delete them")
	press(m, "y enter 1 enter")
	wantRan(t, b)
	press(m, "2 enter")
	if len(b.ran) != 1 || len(b.lists[eventsList]) != 0 {
		t.Errorf("%q", b.ran)
	}
	wantText(t, m, "✓ Deleted 12 events", "There are no events")
	press(m, "u")
	wantText(t, m, "Nothing to undo")
}

func TestModesForDeleting(t *testing.T) {
	doc := `{"id":"5","text":"Door","source":{"id":"101"}}`
	b, m := startList(t, eventsList, "qual", doc)
	press(m, "D")
	wantText(t, m, "Mode qual does not allow deleting")
	press(m, "x")
	lacksText(t, m, "Delete")
	_, m = startList(t, eventsList, "prod", doc)
	press(m, "D")
	wantText(t, m, "Read-only session")
	press(m, "x")
	wantText(t, m, "Go to the device")
	lacksText(t, m, "Delete")
	wantRan(t, b)
}

func TestActionMenu(t *testing.T) {
	b, m := startDevices(t, "dev")
	press(m, "a x")
	wantText(t, m, "╭─ 3 devices", "Add to a group", "Set the availability interval")
	lacksText(t, m, "Child devices") // only for one
	press(m, "/ i n t e r v a l enter 3 x enter")
	wantText(t, m, "Minutes: must be a whole number")
	press(m, "backspace 0 enter")
	wantText(t, m, "Set the interval of 3 devices to 30 minutes?")
	press(m, "y")
	wantRan(t, b, "devices availability set --id - --interval 30 --force < 101 102 103")
}

func TestAddDevicesToAGroup(t *testing.T) {
	b, m := startDevices(t, "dev")
	press(m, "a +")
	wantText(t, m, "Add 3 devices to", "Berlin")
	press(m, "b e r")
	wantText(t, m, "/ ber")
	press(m, "enter")
	wantText(t, m, "Add 3 devices to Berlin?")
	press(m, "y")
	wantRan(t, b, "devicegroups children assign --id 900 --child - --childType asset --force < 101 102 103")
	b.ran = nil
	press(m, "u y")
	wantRan(t, b, "devicegroups children unassign --id 900 --child - --childType asset --force < 101 102 103")
}

func TestEditSeveralDevices(t *testing.T) {
	b, m := startDevices(t, "dev")
	seen := editor(m, func(text string) string { return strings.Replace(text, "{", `{"site":"North",`, 1) })
	press(m, "a e")
	if strings.Contains((*seen)[0], "Pump 1") || !strings.Contains((*seen)[0], `"demo"`) {
		t.Errorf("not only what is the same in all: %s", (*seen)[0])
	}
	wantText(t, m, "Change the JSON of 3 devices?", `+ "site": "North"`)
	press(m, "y")
	wantRan(t, b, `inventory update --id - --data {"site":"North"} --force < 101 102 103`)
	b.ran = nil
	press(m, "u y")
	wantRan(t, b, `inventory update --id - --data {"site":null} --force < 101 102 103`)
}

func TestNewUserWithRoles(t *testing.T) {
	b, m := startList(t, rolesList, "dev", `{"id":"1","name":"admins"}`, `{"id":"2","name":"operators"}`)
	drain(m, m.show(usersList))
	press(m, "n e v a enter")
	wantText(t, m, "New user", "Email")
	press(m, "e v a enter")
	wantText(t, m, "this is not an email address")
	press(m, "@ x down down down space")
	wantText(t, m, "Choose the groups", "operators")
	press(m, "tab tab enter enter")
	wantText(t, m, "Make these 3 changes?", "Create the user eva", "Add eva to admins")
	press(m, "y")
	wantRan(t, b, "users create --userName eva --sendPasswordResetEmail --enabled --email eva@x --force",
		"userreferences addUserToGroup --group 1 --user eva --force", "userreferences addUserToGroup --group 2 --user eva --force")
}

func TestRegisterSeveralDevices(t *testing.T) {
	b, m := startList(t, registrationList, "dev", `{"id":"old","status":"PENDING_ACCEPTANCE"}`)
	press(m, "n")
	m.paste("a-1, a-2;a-1")
	press(m, "enter")
	wantText(t, m, "Register 2 device requests?", "a-1, a-2")
	press(m, "y")
	wantRan(t, b, "deviceregistration register --id - --output json --compact --force < a-1 a-2")
	b.ran = nil
	press(m, "m y")
	wantRan(t, b, "deviceregistration approve --id old --force")
}

func TestOptionsAreDeletedByCategory(t *testing.T) {
	b, m := startList(t, optionsList, "dev", `{"category":"a","key":"x","value":"1"}`, `{"category":"b","key":"x","value":"2"}`, `{"category":"a","key":"y","value":"3"}`)
	press(m, "down e backspace 5 enter")
	wantText(t, m, "Change the value of x?", "− 1", "+ 5")
	press(m, "esc a D y")
	slices.Sort(b.ran)
	wantRan(t, b, "tenantoptions delete --category a --key - --force < x y", "tenantoptions delete --category b --key x --force")
}

func TestSendOperationsAgain(t *testing.T) {
	b, m := startList(t, operationsList, "dev",
		`{"id":"1","deviceId":"101","status":"FAILED","description":"Shell","c8y_Command":{"text":"ls","result":"old"},"failureReason":"x"}`,
		`{"id":"2","deviceId":"102","status":"FAILED","description":"Shell","c8y_Command":{"text":"ls"}}`,
		`{"id":"3","deviceId":"103","status":"SUCCESSFUL","description":"Restart device","c8y_Restart":{}}`,
		`{"id":"4","deviceId":"103","status":"PENDING","c8y_Restart":{}}`)
	b.operations = map[string]string{"op101": `{"status":"SUCCESSFUL"}`, "op102": `{"status":"SUCCESSFUL"}`, "op103": `{"status":"SUCCESSFUL"}`}
	press(m, "a t")
	wantText(t, m, "Make these 2 changes?")
	press(m, "y")
	wantRan(t, b, `operations create --device - --data {"description":"Shell","c8y_Command":{"text":"ls"}} --output json --compact --force < 101 102`,
		`operations create --device 103 --data {"description":"Restart device","c8y_Restart":{}} --output json --compact --force`)
	b.ran = nil
	press(m, "esc esc a l y")
	wantRan(t, b, "operations cancel --id 4 --force")
}

func TestInstallSoftware(t *testing.T) {
	b, m := startDevices(t, "dev")
	b.lists = map[list]map[string]string{softwareList: {"50": `{"id":"50","name":"nano","softwareType":"apt"}`},
		softwareVersionsList: {"51": `{"id":"51","c8y_Software":{"version":"7.2","url":"https://x/nano"}}`}}
	b.operations["op101"], b.operations["op102"] = `{"status":"SUCCESSFUL"}`, `{"status":"SUCCESSFUL"}`
	press(m, "space space o i n s t enter")
	wantText(t, m, "Install software on 2 devices")
	press(m, "space enter space enter enter")
	wantText(t, m, `Send "Install nano 7.2" to 2 devices?`)
	press(m, "y")
	wantRan(t, b, `operations create --device - --data {"description":"Install nano 7.2","c8y_SoftwareUpdate":[{"action":"install","name":"nano","softwareType":"apt","url":"https://x/nano","version":"7.2"}]} --output json --compact --force < 101 102`)
	if q := b.finds[len(b.finds)-1]; q.List != softwareVersionsList && !slices.ContainsFunc(b.finds, func(q Query) bool { return q.List == softwareVersionsList && q.In == "50" }) {
		t.Errorf("%+v", q)
	}
}

func TestBulkOperationForAGroup(t *testing.T) {
	b, m := startDevices(t, "dev")
	press(m, "tab o r e s t enter")
	wantText(t, m, "Bulk operation for Berlin", "Start in minutes")
	press(m, "enter")
	wantText(t, m, `Send "Restart" to all devices of Berlin?`)
	press(m, "y")
	wantRan(t, b, `bulkoperations create --group 900 --startDate 1m --creationRampSec 1 --operation {"description":"Restart device","c8y_Restart":{}} --force`)
}

func TestFilterAndGoTo(t *testing.T) {
	b, m := startDevices(t, "dev")
	press(m, "f down space enter")
	wantText(t, m, "availability available ✕")
	if q := b.finds[len(b.finds)-1]; q.String() != "$filter=(c8y_Availability.status eq 'AVAILABLE') $orderby=name" {
		t.Error(q.String())
	}
	press(m, "x / s m a r t enter")
	wantText(t, m, "New smart group", "c8y_Availability.status eq 'AVAILABLE'")
	press(m, "esc esc")
	lacksText(t, m, "available ✕")
	press(m, ": r e t enter")
	wantText(t, m, "Retention rules 0", "There are no retention rules")
	press(m, "f")
	wantText(t, m, "has no filter")
	press(m, "esc 1")
	wantText(t, m, "╭─ Devices")
}

func TestRequests(t *testing.T) {
	now := time.Date(2026, 5, 2, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		q    Query
		want string
	}{
		{Query{List: alarmsList, Page: 2, Size: 100, In: "5", Filter: alarmsList.spec().usualFilter()},
			"/alarm/alarms?currentPage=2&pageSize=100&source=5&status=ACTIVE%2CACKNOWLEDGED&withSourceAssets=true&withSourceDevices=true"},
		{Query{List: operationsList, Page: 1, Size: 100, In: "7", InFlag: "bulkOperationId", Filter: operationsList.spec().usualFilter()},
			"/devicecontrol/operations?bulkOperationId=7&currentPage=1&dateFrom=2026-04-02T10%3A00%3A00Z&pageSize=100&revert=true"},
		{Query{List: permissionsList, Page: 1, Size: 2000, In: "3"}, "/user/t1/groups/3/roles?currentPage=1&pageSize=2000"},
		{Query{List: softwareVersionsList, Page: 1, Size: 100, In: "9", Text: "1.2"},
			"/inventory/managedObjects?currentPage=1&pageSize=100&query=%24filter%3D%28type+eq+%27c8y_SoftwareBinary%27+and+bygroupid%289%29+and+not%28has%28c8y_Patch%29%29+and+%28c8y_Software.version+eq+%27%2A1.2%2A%27%29%29+%24orderby%3DcreationTime.date+desc&withParents=true"},
	} {
		path, params := c.q.request("t1", now)
		if got := path + "?" + params.Encode(); got != c.want {
			t.Errorf("got  %s\nwant %s", got, c.want)
		}
	}
	if got := docPath(optionsList, "t1", "a b/c/d"); got != "/tenant/options/a%20b/c%2Fd" {
		t.Error(got)
	}
	if got := smartQuery("$filter=(type eq 'a') $orderby=name"); got != "(type eq 'a')" {
		t.Error(got)
	}
}

// Each list must be usable with an empty and a strange document, on each size
func TestEveryListCanBeDrawn(t *testing.T) {
	for l := range listCount {
		if l.spec() == nil {
			t.Fatalf("list %d has no spec", l)
		}
		if !l.grid() {
			continue
		}
		b, m := startList(t, l, "dev", `{"id":"1"}`, `{"id":"2","name":"漢字 `+strings.Repeat("long ", 40)+`","text":"a\nb\u001b[2J","time":"x","c8y_Software":{"version":"1"}}`)
		_ = b
		for _, size := range [][2]int{{130, 30}, {80, 24}, {50, 12}} {
			m.width, m.height = size[0], size[1]
			for _, keys := range []string{"down", "a", "x", "down down", "esc", "esc", "enter", "tab", "esc", "?", "esc", "f", "esc", "esc"} {
				press(m, keys)
				for i, line := range strings.Split(screenText(m), "\n") {
					if w := len([]rune(line)); i >= size[1] || w > size[0] {
						t.Fatalf("%s %v after %q: line %d has %d cells: %q", l.spec().arg, size, keys, i, w, line)
					}
				}
			}
		}
	}
}

// The first frame is drawn before there are rows
func TestStartWithEachList(t *testing.T) {
	for l := range listCount {
		if l.drill() {
			continue
		}
		b := newFake()
		m := newModel(b, Session{Mode: "dev", Tenant: "t1"})
		m.list, m.last[l.area()] = l, l
		m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
		cmd := m.Init()
		wantText(t, m, "╭─ "+l.spec().title)
		drain(m, cmd)
		wantText(t, m, "╭─ "+l.spec().title)
	}
}

func TestNamesInTheDialog(t *testing.T) {
	m := newModel(newFake(), Session{Mode: "dev"})
	rows := []Row{{Title: "Too hot"}, {Title: "Door"}, {Title: "Too hot"}}
	if got := strings.Join(m.rowLines(rows, 80, ""), ""); got != "Too hot (2 times), Door" {
		t.Error(got)
	}
	for i := range 90 {
		rows = append(rows, Row{Title: fmt.Sprint(i)})
	}
	if got := strings.Join(m.rowLines(rows, 1000, ""), ""); !strings.HasSuffix(got, "37 and 52 more") {
		t.Error(got)
	}
}

func TestDescriptionOfARole(t *testing.T) {
	b, m := startList(t, rolesList, "dev", `{"id":"1","name":"admins","description":"old"}`)
	press(m, "x / d e s c enter w enter y")
	wantRan(t, b, "usergroups update --id 1 --name admins --description oldw --force")
}

func TestDocuments(t *testing.T) {
	for _, c := range []struct {
		l    list
		body string
		want int
	}{
		{servicesList, `{"managedObjects":[{"id":"1"},{"id":"2"}]}`, 2}, {servicesList, `{"managedObjects":[]}`, 0},
		{alarmsList, `{"alarms":[{"id":"1"}],"statistics":{}}`, 1}, {featuresList, `[{"key":"a"},{"key":"b"}]`, 2},
		{permissionsList, `{"references":[{"role":{"id":"R"}}]}`, 1}, {permissionsList, `{"roles":[{"id":"R"}]}`, 1},
	} {
		if docs := documents(c.l, []byte(c.body)); len(docs) != c.want {
			t.Errorf("%s: %q", c.body, docs)
		}
	}
}

func TestSeries(t *testing.T) {
	doc := func(v float64, at string) []byte {
		return fmt.Appendf(nil, `{"id":"1","time":"%s","source":{"id":"5"},"type":"x","c8y_Temp":{"T":{"value":%g,"unit":"C"},"note":"x"}}`, at, v)
	}
	items := seriesItems([][]byte{doc(3.5, "2026-01-01T00:02:00Z"), doc(2, "2026-01-01T00:01:00Z"), doc(1, "2026-01-01T00:00:00Z")})
	if len(items) != 1 || items[0].Title != "c8y_Temp.T" || items[0].Value != "3.5 C" || sparkline(items[0].Values, 4) != " ▁▃█" {
		t.Errorf("%+v %q", items, sparkline(items[0].Values, 4))
	}
}

func TestPlural(t *testing.T) {
	for l := range listCount {
		if n := plural(2, l.noun()); strings.HasSuffix(n, "ys") || strings.HasSuffix(n, "ss") {
			t.Error(n)
		}
	}
	if gjson.Get(string(object([]field{{"a", marshal("b")}})), "a").String() != "b" {
		t.Error("object")
	}
}
