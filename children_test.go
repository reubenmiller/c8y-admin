package main

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func refs(ids ...string) string {
	var found []string
	for _, id := range ids {
		found = append(found, `{"managedObject":{"id":"`+id+`","name":"ref `+id+`"}}`)
	}
	return `{"references":[` + strings.Join(found, ",") + `]}`
}

// childBackend has: 101 > 7 (Box) and 8 (Arm) > 9 (Cam, below which is 101 again)
func childBackend(t *testing.T, mode string) (*fakeBackend, *model) {
	t.Helper()
	b, m := startDevices(t, mode)
	b.answers = map[string]string{
		"/inventory/managedObjects/101/childDevices": refs("7", "8"),
		"/inventory/managedObjects/7/childDevices":   refs(),
		"/inventory/managedObjects/8/childDevices":   refs("9"),
		"/inventory/managedObjects/9/childDevices":   refs("101"),
		"/inventory/managedObjects": `{"managedObjects":[{"id":"7","name":"Box","type":"demo_Box","c8y_Availability":{"status":"AVAILABLE"}},` +
			`{"id":"8","name":"Arm","type":"demo_Arm","c8y_ActiveAlarmsStatus":{"major":2}},{"id":"9","name":"Cam","type":"demo_Cam"}]}`,
	}
	press(m, "r enter v left left")
	return b, m
}

func TestChildTree(t *testing.T) {
	_, m := childBackend(t, "dev")
	wantText(t, m, "Child device", "Arm", "  Cam", "Box", "2 major", "available", "Children 3", "enter open", "+ add", "- remove")
	items := m.pageItems()
	var got []string
	for _, item := range items {
		got = append(got, strconv.Itoa(item.Level)+item.Title)
	}
	if want := []string{"0Arm", "1Cam", "0Box"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	if parent := m.parentOf(1); parent.ID != "8" {
		t.Errorf("parent %+v", parent)
	}
}

func TestOpenAChild(t *testing.T) {
	b, m := childBackend(t, "dev")
	b.docs["9"] = `{"id":"9","name":"Cam","deviceParents":{"references":[{"managedObject":{"id":"8","name":"Arm"}}]}}`
	press(m, "down enter")
	wantText(t, m, "Pump 1 › Cam", "Parent", "Arm")
	press(m, "esc")
	wantText(t, m, "Child device")
	if m.open.cursor != 1 || m.open.back != nil {
		t.Errorf("cursor %d", m.open.cursor)
	}
}

func TestRemoveAChildDevice(t *testing.T) {
	b, m := childBackend(t, "dev")
	press(m, "down -")
	wantText(t, m, "Remove Cam from the parent Arm?", "The device is not deleted.")
	press(m, "y u y")
	wantRan(t, b, "devices children unassign --id 8 --childType device --child 9 --force",
		"devices children assign --id 8 --childType device --child 9 --force")
	press(m, "D")
	lacksText(t, m, "Delete")
}

func TestAddChildDevices(t *testing.T) {
	b, m := childBackend(t, "dev")
	press(m, "+")
	wantText(t, m, "Add child devices to Pump 1", "Valve 3")
	// the device itself is left out
	press(m, "P u m p space 1 enter")
	wantText(t, m, "Not possible")
	press(m, "+ V a l enter")
	wantText(t, m, "Add Valve 3 as child of Pump 1?")
	press(m, "y")
	wantRan(t, b, "devices children assign --id 101 --childType device --child 103 --force")
}

func TestReadOnlyChildren(t *testing.T) {
	b, m := childBackend(t, "prod")
	lacksText(t, m, "+ add", "- remove")
	press(m, "+")
	wantText(t, m, "Read-only session (mode prod)")
	press(m, "enter")
	wantText(t, m, "Pump 1 › Arm")
	wantRan(t, b)
}

func TestChildLimits(t *testing.T) {
	b := newFake()
	var many []string
	for i := range childLimit + 5 {
		many = append(many, strconv.Itoa(1000+i))
	}
	b.answers = map[string]string{"/inventory/managedObjects/1/childDevices": refs(many...), "/inventory/managedObjects": `{}`}
	for _, id := range many {
		b.answers["/inventory/managedObjects/"+id+"/childDevices"] = refs()
	}
	items, err := readChildren(b, "1", nil)
	if err != nil || len(items) != childLimit || items[0].Value != moreChildren || items[0].Title != "ref 1000" {
		t.Errorf("%d %v %+v", len(items), err, items[:1])
	}

	// a chain which is longer than the levels which are read
	b.answers = map[string]string{"/inventory/managedObjects": `{}`}
	for i := range 8 {
		b.answers["/inventory/managedObjects/"+strconv.Itoa(i)+"/childDevices"] = refs(strconv.Itoa(i + 1))
	}
	items, err = readChildren(b, "0", nil)
	if err != nil || len(items) != childLevels || items[0].Value != moreChildren {
		t.Errorf("%d %v", len(items), err)
	}
}

func TestSizesOfTheNewSections(t *testing.T) {
	_, m := childBackend(t, "dev")
	m.details[m.open.key].parts[childrenSection].items[0].Value = moreChildren
	for _, size := range [][2]int{{80, 24}, {140, 40}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		wantText(t, m, "there are more", "Arm")
		fits(t, m, size[0])
	}
}
