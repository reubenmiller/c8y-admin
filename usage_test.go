package main

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// fits checks that no line is wider than the terminal
func fits(t *testing.T, m *model, width int) {
	t.Helper()
	for line := range strings.SplitSeq(screenText(m), "\n") {
		if ansi.StringWidth(line) > width {
			t.Errorf("%d wide: %q", ansi.StringWidth(line), line)
		}
	}
}

func startUsage(t *testing.T, l list) (*fakeBackend, *model) {
	t.Helper()
	b := newFake()
	b.answers = map[string]string{
		"/tenant/statistics": `{"usageStatistics":[{"day":"2026-12-27T00:00:00.000Z","requestCount":900,"storageSize":1000},` +
			`{"day":"2026-12-28T00:00:00.000Z","requestCount":1234567,"deviceCount":12,"storageSize":2500000,"alarmsCreatedCount":2,"eventsCreatedCount":3}]}`,
		"/tenant/statistics/summary": `{"day":"2024-01-01","requestCount":1235467,"resources":{"cpu":1500,"memory":2048,"usedBy":[{"name":"oee","cpu":500,"memory":1024,"cause":"Owner"}]},"subscribedApplications":["cockpit"]}`,
		"/tenant/statistics/allTenantsSummary": `[{"tenantId":"t2","tenantCompany":"Beta","requestCount":5},` +
			`{"tenantId":"t1","tenantCompany":"Acme","requestCount":7000,"deviceCount":1,"peakDeviceCount":4}]`,
	}
	m := start(b, "prod")
	m.now = func() time.Time { return time.Date(2026, 12, 28, 10, 30, 0, 0, time.UTC) }
	drain(m, m.show(l))
	return b, m
}

func TestUsage(t *testing.T) {
	b, m := startUsage(t, usageList)
	wantText(t, m, "Whole period", "2026-12-28", "1,234,567", "2.5 MB", "1,235,467")
	screen := screenText(m)
	if strings.Index(screen, "2026-12-28") > strings.Index(screen, "2026-12-27") {
		t.Error("the newest day must be first")
	}
	wantAsked := "/tenant/statistics/summary?dateFrom=2026-11-29&dateTo=2026-12-28"
	if b.asked[0] != wantAsked {
		t.Errorf("%q", b.asked)
	}
	for _, size := range [][2]int{{80, 24}, {140, 40}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		wantText(t, m, "1,234,567")
		fits(t, m, size[0])
	}
	press(m, "enter")
	wantText(t, m, "Requests by day", "All requests", "1,500 mCPU, 2,048 MB", "oee", "500 mCPU, 1,024 MB (owner)", "cockpit")
	asked := len(b.asked)
	press(m, "v")
	wantText(t, m, "dateFrom", "subscribedApplications")
	if len(b.asked) != asked {
		t.Errorf("the JSON was read again: %q", b.asked[asked:])
	}
}

func TestUsageByTenant(t *testing.T) {
	b, m := startUsage(t, usageByTenantList)
	wantText(t, m, "Acme", "7,000", "Beta")
	screen := screenText(m)
	if strings.Index(screen, "Acme") > strings.Index(screen, "Beta") {
		t.Error("the most requests must be first")
	}
	wantText(t, m, "Most devices") // in the panel
	press(m, "f left enter")
	if last := b.asked[len(b.asked)-1]; last != "/tenant/statistics/allTenantsSummary?dateFrom=2026-12-22&dateTo=2026-12-28" {
		t.Errorf("%q", last)
	}
	wantText(t, m, "last 7 days")
}

func TestUsageWithoutPermission(t *testing.T) {
	b, m := startUsage(t, usageByTenantList)
	delete(b.answers, "/tenant/statistics/allTenantsSummary")
	press(m, "r")
	wantText(t, m, "Could not load", "does not exist")
}

func TestPeriods(t *testing.T) {
	now := time.Date(2026, 3, 10, 23, 0, 0, 0, time.UTC)
	for period, want := range map[string]string{"7d": "2026-03-04 2026-03-10", "30d": "2026-02-09 2026-03-10", "month": "2026-03-01 2026-03-10",
		"lastMonth": "2026-02-01 2026-02-28", "90d": "2025-12-11 2026-03-10"} {
		from, to := periodDates(period, now)
		if got := from + " " + to; got != want {
			t.Errorf("%s: %s", period, got)
		}
	}
	if got := thousands(1234567) + " " + thousands(100) + " " + thousands(-1000); got != "1,234,567 100 -1,000" {
		t.Error(got)
	}
}
