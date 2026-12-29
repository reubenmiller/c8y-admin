package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// openLog shows a file with 200 lines
func openLog(t *testing.T) *model {
	t.Helper()
	_, m := startDevices(t, "dev")
	var log strings.Builder
	for i := 1; i <= 200; i++ {
		level, text := "INFO", "sent the values"
		switch {
		case i%50 == 0:
			level, text = "ERROR", "Timeout after 30s (sensor.a)"
		case i%20 == 5:
			level, text = "WARN", "slow answer of sensor-a"
		}
		fmt.Fprintf(&log, "%03d %s %s\n", i, level, text)
	}
	m.viewFile(file{text: []byte(log.String()), item: Item{Title: "agent.log"}, of: "of Pump 1", name: "agent.log", config: true})
	return m
}

func TestSearchInAFile(t *testing.T) {
	m := openLog(t)
	wantText(t, m, "/ search   & only matching lines", "001 INFO", "line 1 of 200")
	press(m, "/")
	typeText(m, "timeout")
	wantText(t, m, "1 of 4", "050 ERROR Timeout", "regex ^R") // moves while typing, and ignores the case
	press(m, "enter n n")
	wantText(t, m, "/ timeout  3 of 4", "▌ 150 ERROR")
	press(m, "n n")
	wantText(t, m, "1 of 4, went on at the top", "▌ 050 ERROR")
	press(m, "N")
	wantText(t, m, "4 of 4, went on at the end", "▌ 200 ERROR")
	// from where the user is now, not from the last match
	press(m, "g n")
	wantText(t, m, "1 of 4", "▌ 050 ERROR")
	// a capital letter counts
	press(m, "/")
	typeText(m, "tImeout")
	wantText(t, m, "no match")
	press(m, "esc")
	wantText(t, m, "/ timeout  1 of 4")
	press(m, "/ up")
	wantText(t, m, "/ timeout▏")
	press(m, "ctrl+t")
	wantText(t, m, "no match")
	press(m, "ctrl+t esc esc")
	wantText(t, m, "/ search   & only")
	if m.popup != filePopup {
		t.Fatal("closed with the search")
	}
	press(m, "n") // the last one again
	wantText(t, m, "/ timeout")
	press(m, "esc esc")
	if m.popup != noPopup {
		t.Error("not closed")
	}
}

func TestSearchWithARegularExpression(t *testing.T) {
	m := openLog(t)
	press(m, "/")
	typeText(m, "sensor.a")
	wantText(t, m, "1 of 4") // the point is a point
	press(m, "ctrl+r")
	wantText(t, m, "1 of 14")
	press(m, "ctrl+u")
	typeText(m, `error|warn \S+ (`)
	wantText(t, m, "missing closing )")
	press(m, "enter")
	if m.view.prompt == 0 {
		t.Error("a wrong expression was accepted")
	}
	press(m, "backspace backspace enter")
	wantText(t, m, `/ error|warn \S+ regex  1 of 14`)
	press(m, "/")
	typeText(m, "x*") // matches everywhere, but nothing which can be shown
	wantText(t, m, "no match")
}

func TestFilterOfAFile(t *testing.T) {
	m := openLog(t)
	press(m, "&")
	typeText(m, "ERROR")
	wantText(t, m, "4 of 200 lines", "050 ERROR", "200 ERROR")
	lacksText(t, m, "INFO")
	press(m, "enter + +")
	wantText(t, m, "& ERROR  4 of 200 lines and 2 around", "048 INFO", "052 INFO", "┄┄┄", "098 INFO")
	lacksText(t, m, "053 INFO")
	press(m, "- - y")
	wantText(t, m, "Copied 4 lines")
	// search in what is left
	press(m, "/")
	typeText(m, "150")
	press(m, "enter")
	wantText(t, m, "1 of 1", "▌ 150 ERROR")
	press(m, "&")
	typeText(m, "zzz")
	typeText(m, "err") // the place is not lost while nothing matches
	wantText(t, m, "4 of 200 lines", "▌ 150 ERROR")
	press(m, "enter")
	// without the filter, the line is still there, with what was around it
	press(m, "& ctrl+u enter")
	wantText(t, m, "▌ 150 ERROR", "149 INFO", "151 INFO")
	press(m, "&")
	typeText(m, "!info")
	press(m, "enter")
	wantText(t, m, "& !info  14 of 200 lines", "WARN")
	lacksText(t, m, "INFO")
	press(m, "&")
	wantText(t, m, "& !info▏") // to change it
	press(m, "ctrl+u")
	typeText(m, "zzz")
	wantText(t, m, "0 of 200 lines", "No line matches the filter")
	press(m, "esc")
	wantText(t, m, "& !info  14 of 200 lines")
}

func TestMoveInAFile(t *testing.T) {
	m := openLog(t)
	press(m, "#")
	wantText(t, m, "    1  001 INFO")
	press(m, ":")
	typeText(m, "120")
	press(m, "enter")
	wantText(t, m, "  120  120 INFO")
	press(m, ":")
	typeText(m, "abc")
	press(m, "enter")
	wantText(t, m, "write the number of a line")
	press(m, "esc G")
	wantText(t, m, "200 ERROR", "100%")
	press(m, "g")
	wantText(t, m, "line 1 of 200")
	before := m.view.top
	press(m, "space")
	if m.view.top != before+m.view.space-1 {
		t.Errorf("one page is %d", m.view.top)
	}
	press(m, "b")
	if m.view.top != 0 {
		t.Errorf("back at %d", m.view.top)
	}
	press(m, "?")
	wantText(t, m, "Logs, configurations and other files", "regular expression")
	press(m, "esc")
	wantText(t, m, "agent.log", "001 INFO")
	press(m, "q")
	if m.popup != noPopup {
		t.Error("q does not close")
	}
	press(m, "?")
	wantText(t, m, "Selection")
	press(m, "esc")
	if m.popup != noPopup {
		t.Error("the file came back")
	}
}

func TestLongLinesOfAFile(t *testing.T) {
	_, m := startDevices(t, "dev")
	long := strings.Repeat("0123456789", 40) + "needle ü" + strings.Repeat("x", 300)
	m.viewFile(file{text: []byte("a\x1b[31mb\tc\r\n" + long + "\nend"), item: Item{Title: "f"}})
	wantText(t, m, "ab    c", "needle ü", "end")
	press(m, "/")
	typeText(m, "9needle ü")
	press(m, "enter")
	press(m, "S")
	wantText(t, m, "needle üxx", "›") // moved to the match
	for range 40 {
		press(m, "left")
	}
	wantText(t, m, "ab    c", "▌ 01234")
	lacksText(t, m, "needle üx")
	for range 25 {
		press(m, "right")
	}
	wantText(t, m, "needle üx")
	press(m, "S")
	wantText(t, m, "ab    c", "needle ü")
	// nothing of the lines is lost when they are cut
	var all strings.Builder
	for _, row := range m.view.rows {
		all.WriteString(m.view.lines[row.line][row.from:row.to])
	}
	if want := "ab    c" + long + "end"; all.String() != want {
		t.Errorf("%q", all.String())
	}
	for _, text := range []string{"", "\n\n"} {
		m.viewFile(file{text: []byte(text)})
		wantText(t, m, "The file is empty")
		press(m, "/ x enter n N + G g & y esc esc S #")
		wantText(t, m, "The file is empty")
	}
}

// The largest file which can be read has 5 MB. Typing must not wait for it
func TestLargeFileIsFast(t *testing.T) {
	_, m := startDevices(t, "dev")
	var log strings.Builder
	size := fileLimit
	if raceEnabled() { // the time is not checked, and it would take very long
		size /= 50
	}
	for i := 0; log.Len() < size; i++ {
		fmt.Fprintf(&log, "2026-12-29T10:00:00.000Z agent[%d]: INFO the values of sensor-%d were sent\n", i, i%7)
	}
	took := map[string]time.Duration{}
	measure := func(name string, do func()) {
		start := time.Now()
		do()
		_ = m.View()
		took[name] = time.Since(start)
	}
	measure("open", func() { m.viewFile(file{text: []byte(log.String())}) })
	measure("draw", func() { press(m, "down") })
	press(m, "/")
	measure("search", func() { typeText(m, "s") })
	press(m, "ctrl+r")
	measure("regex", func() { typeText(m, `ensor-[35]\b`) })
	press(m, "enter")
	measure("next", func() { press(m, "n") })
	press(m, "&")
	measure("filter", func() { typeText(m, "6") })
	t.Log(took)
	if slow := 2 * time.Second; !raceEnabled() && slices.ContainsFunc([]string{"draw", "next"}, func(name string) bool { return took[name] > slow/20 }) {
		t.Error(took)
	}
}

// A configuration can be one long line
func TestSearchInOneLongLine(t *testing.T) {
	_, m := startDevices(t, "dev")
	var line strings.Builder
	for i := range 2000 {
		fmt.Fprintf(&line, `{"id":%d,"port":%d},`, i, 1000+i)
	}
	m.viewFile(file{text: []byte(line.String())})
	press(m, "/")
	typeText(m, `port":1999`)
	wantText(t, m, "1 of 1", `"port":1999`)
	press(m, "ctrl+u")
	typeText(m, `port`)
	press(m, "enter n n n")
	wantText(t, m, "4 of 2000", `"port":1003`)
	press(m, "N G N")
	wantText(t, m, "2000 of 2000", `"port":2999`)
	press(m, "S n")
	wantText(t, m, `"port":`, "›")
}
