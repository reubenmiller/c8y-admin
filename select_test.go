package main

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func position(t *testing.T, m *model, text string) (int, int) {
	t.Helper()
	for y, line := range strings.Split(screenText(m), "\n") {
		if before, _, ok := strings.Cut(line, text); ok {
			return ansi.StringWidth(before), y
		}
	}
	t.Fatalf("no %q on the screen:\n%s", text, screenText(m))
	return 0, 0
}

func drag(m *model, fromX, fromY, toX, toY int) {
	m.Update(tea.MouseClickMsg{X: fromX, Y: fromY, Button: tea.MouseLeft})
	m.Update(tea.MouseMotionMsg{X: toX, Y: toY, Button: tea.MouseLeft})
	m.View()
	_, cmd := m.Update(tea.MouseReleaseMsg{X: toX, Y: toY, Button: tea.MouseLeft})
	drain(m, cmd)
}

func startCopy(t *testing.T) (*fakeBackend, *model, *[]string) {
	b, m := startDevices(t, "dev")
	copied := &[]string{}
	m.copyText = copyTo(copied)
	return b, m, copied
}

func copyTo(copied *[]string) func(string) tea.Cmd {
	return func(s string) tea.Cmd { *copied = append(*copied, s); return nil }
}

func wantCopied(t *testing.T, copied *[]string, want string) {
	t.Helper()
	if len(*copied) != 1 || (*copied)[0] != want {
		t.Errorf("copied %q, not %q", *copied, want)
	}
	*copied = nil
}

func TestSelectText(t *testing.T) {
	_, m, copied := startCopy(t)
	press(m, "enter")
	x, y := position(t, m, "SN-0")
	drag(m, x, y, x+3, y)
	wantCopied(t, copied, "SN-0")
	wantText(t, m, `Copied "SN-0"`)
	drag(m, x+3, y, x, y) // to the left
	wantCopied(t, copied, "SN-0")
	// several lines, over the frame: only what is inside
	x, y = position(t, m, "ID  ")
	drag(m, x, y, 500, y+1)
	if got := (*copied)[0]; !strings.HasPrefix(got, "ID ") || !strings.Contains(got, "\nType ") || strings.ContainsAny(got, "│╭") || strings.Contains(got, " \n") {
		t.Errorf("%q", got)
	}
	*copied = nil
	// the title is one line
	x, y = position(t, m, "Pump 1 ─")
	drag(m, x, y, x+5, y+9)
	wantCopied(t, copied, "Pump 1")
	drag(m, x, y, 500, y)
	if got := (*copied)[0]; !strings.HasPrefix(got, "Pump 1 ─") || !strings.HasSuffix(got, " device 101") {
		t.Errorf("%q", got)
	}
	*copied = nil
	drag(m, x-1, y, x-1, y) // a click does not copy
	if len(*copied) != 0 {
		t.Errorf("%q", *copied)
	}
}

func TestSelectOnlyInOnePanel(t *testing.T) {
	_, m, copied := startCopy(t)
	x, y := position(t, m, "Pump 1  ")
	drag(m, x, y, 500, y+1)
	if got := (*copied)[0]; !strings.HasPrefix(got, "Pump 1") || !strings.Contains(got, "Pump 2") || strings.Contains(got, "│") || strings.Contains(got, "Serial") {
		t.Errorf("%q", got)
	}
}

func TestStopASelection(t *testing.T) {
	_, m, copied := startCopy(t)
	press(m, "enter")
	x, y := position(t, m, "SN-0")
	m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	m.Update(tea.MouseMotionMsg{X: x + 2, Y: y, Button: tea.MouseLeft})
	before := screenText(m)
	m.notice = "something new" // the text does not move while it is selected
	if screenText(m) != before {
		t.Error("the screen changed")
	}
	press(m, "esc")
	m.Update(tea.MouseReleaseMsg{X: x + 2, Y: y, Button: tea.MouseLeft})
	if len(*copied) != 0 || m.focus != onPage {
		t.Errorf("%q", *copied)
	}
}

func TestSelectOutput(t *testing.T) {
	b, m, copied := startCopy(t)
	output := "total 2\n  a │ 漢字 x\n\x1b[31mred\x1b[0m\x07\n" + strings.Repeat("more\n", 100)
	b.operations["op101"] = string(object([]field{{"status", marshal("SUCCESSFUL")}, {"c8y_Command", marshal(map[string]string{"text": "ls", "result": output})}}))
	press(m, "s l s enter")
	x, y := position(t, m, "total 2")
	drag(m, x+2, y, 500, y+2)
	wantCopied(t, copied, "tal 2\n  a │ 漢字 x\nred")
	x, y = position(t, m, "字 x")
	drag(m, x, y, x+3, y)
	wantCopied(t, copied, "字 x")
	press(m, "y")
	wantCopied(t, copied, "total 2\n  a │ 漢字 x\nred\n"+strings.TrimSuffix(strings.Repeat("more\n", 100), "\n"))
	press(m, "esc c y")
	if got := (*copied)[0]; !strings.HasPrefix(got, `✓ Send "$ ls" to Pump 1`) {
		t.Errorf("%q", got)
	}
	*copied = nil
	press(m, "c y")
	if got := (*copied)[0]; !strings.HasPrefix(got, "c8y operations create --device 101 ") || strings.Contains(got, "\n") {
		t.Errorf("%q", got)
	}
}

func TestCopyIDs(t *testing.T) {
	_, m, copied := startCopy(t)
	press(m, "y")
	wantCopied(t, copied, "101")
	press(m, "a y")
	wantCopied(t, copied, "101\n102\n103")
	wantText(t, m, "Copied 3 IDs")
	press(m, "esc enter y")
	wantCopied(t, copied, "101")
}

func TestSelectOnEverySize(t *testing.T) {
	for _, size := range [][2]int{{5, 2}, {20, 5}, {40, 10}, {96, 20}, {200, 50}} {
		_, m, _ := startCopy(t)
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		for range 2 {
			for y := 0; y <= size[1]; y += 1 + size[1]/12 {
				for x := 0; x <= size[0]; x += 1 + size[0]/12 {
					m.View()
					m.mouseDown(x, y)
					m.mouseMoved(size[0]-x, size[1]-y)
					for i, line := range strings.Split(m.View().Content, "\n") {
						if ansi.StringWidth(line) > size[0] || i >= size[1] {
							t.Fatalf("%v: line %d is too wide: %q", size, i, line)
						}
					}
					_ = m.selecting.text()
					m.selecting = nil
				}
			}
			press(m, "enter")
		}
	}
}
