package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// alarmAt is an alarm which was raised some minutes before the start of the test
func alarmAt(id int, minutes int, text string) string {
	return fmt.Sprintf(`{"id":"%d","text":"%s","severity":"MAJOR","status":"ACTIVE","type":"t","time":"%s","source":{"id":"101","name":"Pump 1"}}`,
		id, text, chartNow.Add(-time.Duration(minutes)*time.Minute).Format(time.RFC3339))
}

func rowsOf(docs ...string) []Row {
	var rows []Row
	for _, doc := range docs {
		rows = append(rows, makeRow(alarmsList, []byte(doc)))
	}
	return rows
}

func startLive(t *testing.T) (*fakeBackend, *model) {
	t.Helper()
	b, m := startList(t, alarmsList, "dev", alarmAt(1, 10, "First"), alarmAt(2, 20, "Second"), alarmAt(3, 30, "Third"))
	m.now = func() time.Time { return chartNow }
	return b, m
}

func update(m *model, more bool, docs ...string) {
	m.liveBusy = true
	_, cmd := m.Update(liveMsg{page: m.page(), gen: m.page().gen, rows: rowsOf(docs...), more: more})
	drain(m, cmd)
}

func titlesOf(m *model) string {
	var names []string
	for _, row := range m.page().shown {
		names = append(names, row.Title)
	}
	return strings.Join(names, " ")
}

func wantRows(t *testing.T, m *model, rows, cursor string) {
	t.Helper()
	p := m.page()
	if got := titlesOf(m); got != rows || p.shown[p.cursor].Title != cursor {
		t.Errorf("rows %q at %q, want %q at %q", got, p.shown[p.cursor].Title, rows, cursor)
	}
}

func TestLiveRowsComeInAndTheCursorStays(t *testing.T) {
	_, m := startLive(t)
	wantText(t, m, "● live", "R pause")
	wantRows(t, m, "First Second Third", "First")
	update(m, false, alarmAt(4, 1, "New"), alarmAt(1, 10, "First"), alarmAt(2, 20, "Changed"), alarmAt(3, 30, "Third"))
	wantRows(t, m, "New First Changed Third", "First")
	wantText(t, m, "• ", "New")
}

func TestLiveRowsWhichDoNotFitDisappear(t *testing.T) {
	_, m := startLive(t)
	update(m, false, alarmAt(1, 10, "First"), alarmAt(3, 30, "Third"))
	wantRows(t, m, "First Third", "First")
}

func TestLiveKeepsTheRowAtTheCursorAndTheSelection(t *testing.T) {
	_, m := startLive(t)
	press(m, "down space") // selects Second, the cursor goes to Third
	update(m, false, alarmAt(1, 10, "First"))
	wantRows(t, m, "First Second Third", "Third")
	wantText(t, m, "1 selected", "row at the cursor left the list")
	press(m, "up up")
	update(m, false, alarmAt(1, 10, "First"))
	wantRows(t, m, "First Second", "First")
	if !mark(m, "2") {
		t.Error("the selection is lost")
	}
}

func TestLiveKeepsOlderPages(t *testing.T) {
	_, m := startLive(t)
	// the answer is only the first page: what is older is not gone
	update(m, true, alarmAt(1, 10, "First"), alarmAt(2, 20, "Second"))
	wantRows(t, m, "First Second Third", "First")
	// a row which is newer than the oldest one of the answer is gone
	press(m, "down down")
	update(m, true, alarmAt(1, 10, "First"), alarmAt(3, 30, "Third"))
	wantRows(t, m, "First Third", "Third")
	// only new rows, with a hole to the known ones
	update(m, true, alarmAt(9, 1, "Much newer"))
	wantRows(t, m, "First Third", "Third")
	wantText(t, m, "many new rows, r reloads")
}

func TestLiveDoesNotMoveTheView(t *testing.T) {
	var docs []string
	for i := range 40 {
		docs = append(docs, alarmAt(100+i, 10+i, fmt.Sprintf("Alarm %02d", i)))
	}
	_, m := startList(t, alarmsList, "dev", docs...)
	m.now = func() time.Time { return chartNow }
	press(m, "end up up")
	p := m.page()
	at, title := p.cursor-p.offset, p.shown[p.cursor].Title
	update(m, false, append([]string{alarmAt(1, 1, "New 1"), alarmAt(2, 2, "New 2")}, docs...)...)
	if p.cursor-p.offset != at || p.shown[p.cursor].Title != title {
		t.Errorf("line %d, %q", p.cursor-p.offset, p.shown[p.cursor].Title)
	}
	wantText(t, m, "2 new above")
}

func TestLiveCursorStaysIfTheSearchNoLongerMatches(t *testing.T) {
	_, m := startLive(t)
	press(m, "/ d enter down")
	wantRows(t, m, "Second Third", "Third")
	update(m, false, alarmAt(1, 10, "First"), alarmAt(2, 20, "Second"), alarmAt(3, 30, "Gone"))
	wantRows(t, m, "Second Third", "Third")
}

func TestLivePausesWhileTheUserDoesSomething(t *testing.T) {
	_, m := startLive(t)
	for name, keys := range map[string][2]string{"a dialog": {"m", "esc"}, "a menu": {"x", "esc"}, "the search": {"/", "esc"}, "the help": {"?", "esc"}} {
		press(m, keys[0])
		if m.liveRead() != nil {
			t.Errorf("reads during %s", name)
		}
		press(m, keys[1])
	}
	// an answer which comes while a dialog is open changes nothing
	press(m, "m")
	update(m, false, alarmAt(4, 1, "New"))
	press(m, "esc")
	wantRows(t, m, "First Second Third", "First")
	press(m, "R")
	wantText(t, m, "paused", "R continue")
	if m.liveRead() != nil {
		t.Error("reads while paused")
	}
	b := m.backend.(*fakeBackend)
	n := len(b.finds)
	press(m, "R")
	if len(b.finds) != n+1 {
		t.Errorf("%d requests after going on", len(b.finds)-n)
	}
}

func TestOneLiveRequestAtATime(t *testing.T) {
	_, m := startLive(t)
	if m.liveRead() == nil || m.liveRead() != nil {
		t.Error("not one request")
	}
	// only the lists of what happened. 3 are the users
	m.liveBusy = false
	press(m, "3")
	if m.liveRead() != nil {
		t.Error("reads the users")
	}
}

func TestLiveErrorIsShownOnce(t *testing.T) {
	_, m := startLive(t)
	fail := func() {
		m.Update(liveMsg{page: m.page(), gen: m.page().gen, err: errors.New("no network")})
	}
	fail()
	wantText(t, m, "Could not update the alarms: no network")
	press(m, "down")
	fail()
	lacksText(t, m, "Could not update")
	wantRows(t, m, "First Second Third", "Second")
	m.refreshTime = time.Millisecond
	m.liveWaiting = false
	if msg := m.liveSchedule()(); msg == nil || !m.page().liveFailed {
		t.Error("not tried again")
	}
}

func TestLiveAlarmsOfADevicePage(t *testing.T) {
	_, m := startDevices(t, "dev")
	press(m, "enter 2")
	m.refreshTime, m.liveWaiting = time.Millisecond, false
	msg, ok := m.liveSchedule()().(liveTickMsg)
	if !ok || !msg.target.onPage {
		t.Fatalf("%#v", msg)
	}
	m.refreshTime = 0
	m.backend.(*fakeBackend).activity = Activity{Alarms: []Item{{ID: "9", Title: "Just raised", Severity: "MAJOR"}}}
	_, cmd := m.Update(msg)
	drain(m, cmd)
	wantText(t, m, "Just raised")
}
