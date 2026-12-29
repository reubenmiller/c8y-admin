package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

const (
	textEvent  = `{"id":"e1","text":"The log was sent","type":"demo_Log","time":"2026-12-28T10:00:00Z","source":{"id":"101","name":"Pump 1"},"c8y_IsBinary":{"name":"../../agent.log","length":10,"type":"text/plain"}}`
	imageEvent = `{"id":"e2","text":"A photo","type":"demo_Photo","time":"2026-12-28T09:00:00Z","source":{"id":"101","name":"Pump 1"},"c8y_IsBinary":{},"name":"photo.png","contentType":"image/png","length":6}`
	plainEvent = `{"id":"e3","text":"Nothing attached","type":"demo_Door","time":"2026-12-28T08:00:00Z","source":{"id":"101","name":"Pump 1"}}`
)

func startEvents(t *testing.T, mode string) (*fakeBackend, *model) {
	t.Helper()
	b, m := startList(t, eventsList, mode, textEvent, imageEvent, plainEvent)
	b.files = map[string]string{"e1": "started\nok", "e2": "\x89PNG\x00\x01"}
	return b, m
}

func TestShowTheFileOfAnEvent(t *testing.T) {
	_, m := startEvents(t, "prod")
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 24})
	wantText(t, m, "File", "../../agent.log", "photo.png", "p show file", "w save file")
	press(m, "p")
	wantText(t, m, "started", "of the event The log was sent", "w save")
	lacksText(t, m, "e edit")
	press(m, "esc down p")
	wantText(t, m, "photo.png is not a text (image/png, 6 B). Press w to save it")
	press(m, "down p")
	wantText(t, m, "Nothing attached has no file")
}

func TestSaveTheFileOfAnEvent(t *testing.T) {
	b, m := startEvents(t, "prod")
	press(m, "w")
	// only the last part of the name
	wantText(t, m, "Save as   agent.log")
	path := filepath.Join(t.TempDir(), "a.log")
	typeText(m, path)
	press(m, "enter")
	wantRan(t, b, "events downloadBinary --id e1 --outputFileRaw "+path)
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the file was not reserved: %v", err)
	}
}

func TestLocalName(t *testing.T) {
	for name, want := range map[string]string{"../../etc/passwd": "passwd", `c:\a\b.txt`: "b.txt", "..": "file", "": "file", "a{id}.log": "a_id_.log"} {
		if got := localName(name); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
}

func TestAttachAFile(t *testing.T) {
	b, m := startEvents(t, "dev")
	press(m, "down down x")
	wantText(t, m, "Attach a file")
	lacksText(t, m, "Show the file")
	press(m, "/")
	typeText(m, "Attach")
	press(m, "enter")
	path := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(path, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	typeText(m, path)
	press(m, "enter")
	wantText(t, m, "Attach note.txt to Nothing attached?")
	press(m, "y")
	wantRan(t, b, "events createBinary --id e3 --file "+path+" --force")
}

func TestFileInTheEventsOfADevice(t *testing.T) {
	b, m := startDevices(t, "dev")
	b.lists = map[list]map[string]string{eventsList: {"e1": textEvent, "e3": plainEvent}}
	b.files = map[string]string{"e1": "started\nok"}
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 24})
	press(m, "enter 4")
	wantText(t, m, "agent.log, 10 B", "p show file", "w save file")
	press(m, "p")
	wantText(t, m, "started", "of the event The log was sent")
	press(m, "esc down")
	lacksText(t, m, "p show file")
	press(m, "p")
	wantText(t, m, "has no file")
}

func TestShowAFileOfTheRepository(t *testing.T) {
	b, m := startList(t, filesList, "prod", `{"id":"12","name":"notes.txt","contentType":"text/plain","length":5}`,
		`{"id":"13","name":"zz.bin","length":9000000}`)
	b.files = map[string]string{"binary 12": "hello"}
	press(m, "p")
	wantText(t, m, "hello", "of the repository")
	press(m, "esc down p")
	wantText(t, m, "too large to show. Press w to save it")
	press(m, "w")
	path := filepath.Join(t.TempDir(), "zz.bin")
	typeText(m, path)
	press(m, "enter")
	if !strings.Contains(strings.Join(b.ran, ";"), "binaries get --id 13 --outputFileRaw "+path) {
		t.Errorf("ran %q", b.ran)
	}
}
