//go:build !windows

package main

import (
	"strings"
	"testing"
)

func TestE2EChartOfMeasurements(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "admin")
	term.wait("Chiller 005")
	term.send("/chiller 010\r\r")
	term.wait("─ Chiller 010 ─", "Overview")
	term.send("5")
	term.wait("Series", "c8y_Temperature.T", "demo_Pressure.inlet")
	term.snap("b1-series")
	term.send("\r")
	term.wait("c8y_Temperature.T  of Chiller 010", "Last 24 hours, until now", "Lowest", "1 value per minute")
	term.snap("b2-chart")
	term.send("t")
	term.wait("Period", "7 days", "From and to")
	term.send("4")
	term.wait("Last 7 days, until now", "1 value per hour")
	term.waitGone("Loading")
	term.snap("b3-week")
	term.send("n")
	term.wait("demo_Pressure.inlet  of Chiller 010", " bar")
	term.waitGone("Loading")
	term.snap("b4-next")
	term.send("x")
	term.wait("Copy the values as CSV")
	term.esc()
	term.esc()
	term.wait("Series", "c8y_Temperature.T")
	term.send("q")
	term.waitExit()
}

// cursorLine is the line of the list with the cursor
func cursorLine(term *terminal) string {
	for line := range strings.SplitSeq(term.text(), "\n") {
		if strings.Contains(line, "▌") {
			return line
		}
	}
	return ""
}

func TestE2ELiveAlarms(t *testing.T) {
	parallel(t)
	device := strings.TrimSpace(c8y(t, "devices", "list", "--name", "Gateway 004", "--select", "id", "-o", "csv"))
	term := openAdmin(t, "", "admin", "alarms")
	term.wait("Alarms", "● live")
	term.send("\x1b[B\x1b[B") // down
	term.wait("▌")
	before := cursorLine(term)
	c8y(t, "alarms", "create", "--device", device, "--severity", "MINOR", "--type", "demo_LiveTest", "--text", "Raised while the list is open", "--force")
	term.wait("Raised while the list is open")
	after := cursorLine(term)
	// the age of an alarm can change, so the text and the device are compared
	if before[:40] != after[:40] {
		t.Errorf("the cursor moved from %q to %q", before, after)
	}
	term.snap("b5-live")
	term.send("R")
	term.wait("paused, R continues")
	term.snap("b6-paused")
	term.send("R")
	term.wait("● live")
	term.send("q")
	term.waitExit()
}
