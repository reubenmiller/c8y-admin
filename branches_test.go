package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func startOptions(t *testing.T, mode string) (*fakeBackend, *model) {
	t.Helper()
	return startList(t, optionsList, mode, `{"category":"mail","key":"host","value":"h1"}`, `{"category":"alarm","key":"zeta","value":"z1"}`,
		`{"category":"alarm","key":"Beta","value":"b1"}`, `{"category":"alarm-x","key":"only","value":"o1"}`)
}

// titles of the list, with a star at the cursor
func shownTitles(m *model) string {
	var out []string
	for i, row := range m.page().shown {
		title := row.Title
		if row.Branch {
			title += ":"
		}
		if i == m.page().cursor {
			title += "*"
		}
		out = append(out, title)
	}
	return strings.Join(out, " ")
}

func TestOptionsAreATree(t *testing.T) {
	_, m := startOptions(t, "dev")
	want := func(shown string) {
		t.Helper()
		if got := shownTitles(m); got != shown {
			t.Errorf("%q, not %q", got, shown)
		}
	}
	want("alarm:* Beta zeta alarm-x: only mail: host")
	wantText(t, m, "Options 4", "▾ alarm  2", "    Beta", "Category and key", "╭─ alarm ─", "Beta  b1", "enter fold")
	press(m, "enter")
	want("alarm:* alarm-x: only mail: host")
	wantText(t, m, "▸ alarm  2", "Options 4")
	press(m, "l down down h")
	want("alarm:* Beta zeta alarm-x: only mail: host")
	press(m, "down z") // the category gets the cursor of its row
	want("alarm:* alarm-x: mail:")
	press(m, "/ h 1")
	want("mail: host*")
	wantText(t, m, "1 of 4")
	press(m, "enter esc")
	want("alarm: alarm-x: mail:*")
	press(m, "z")
	want("alarm: Beta zeta alarm-x: only mail:* host")
	press(m, "/ a l a r m - enter") // the category too
	want("alarm-x: only*")
	press(m, "esc")
	clickOn(t, m, "▾ alarm  2", 3)
	want("alarm:* alarm-x: only mail: host")
}

func TestSelectInATree(t *testing.T) {
	b, m := startOptions(t, "dev")
	press(m, "space")
	wantText(t, m, "2 selected", "✓ ▾ alarm")
	press(m, "space") // the first one in it
	wantText(t, m, "1 selected", symSome+" ▾ alarm")
	press(m, "esc home enter a") // also what is folded
	wantText(t, m, "4 selected")
	press(m, "a")
	lacksText(t, m, "selected")
	press(m, "D")
	wantText(t, m, "Delete 2 tenant options?", "Beta, zeta")
	press(m, "y")
	wantRan(t, b, "tenantoptions delete --category alarm --key - --force < Beta zeta")
}

func TestActionsOnACategory(t *testing.T) {
	_, m := startOptions(t, "dev")
	press(m, "e")
	wantText(t, m, "only for one at a time")
	press(m, "down n k e y tab v enter")
	wantText(t, m, "Create the option key", "alarm")
	press(m, "esc / o n l y enter e")
	wantText(t, m, "Value of only")
	press(m, "esc esc")
	copied := &[]string{}
	m.copyText = copyTo(copied)
	press(m, "home y")
	wantCopied(t, copied, "alarm/Beta\nalarm/zeta")
}

func TestTreeHasAllRowsOnce(t *testing.T) {
	_, m := startOptions(t, "prod")
	for _, keys := range []string{"", "z", "z", "down enter", "/ a", "esc", "r"} {
		press(m, keys)
		var ids []string
		for _, row := range m.page().rows() {
			ids = append(ids, row.ID)
		}
		if n := len(slices.Compact(slices.Sorted(slices.Values(ids)))); n != len(ids) || slices.Contains(ids, "alarm/") {
			t.Errorf("%q: %q", keys, ids)
		}
		for _, line := range strings.Split(screenText(m), "\n") {
			if ansi.StringWidth(line) > m.width {
				t.Errorf("too wide: %q", line)
			}
		}
	}
}
