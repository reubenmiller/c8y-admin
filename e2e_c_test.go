//go:build !windows

package main

import (
	"strings"
	"testing"
)

func externalIDs(t *testing.T, device string) string {
	t.Helper()
	return c8y(t, "identity", "list", "--device", device, "--select", "type,externalId", "-o", "csv")
}

func TestE2EExternalIDs(t *testing.T) {
	parallel(t)
	id := deviceID(t, "Meter 213")
	term := openAdmin(t, "", "admin")
	term.wait("Chiller 005")
	term.send("/meter 213\r\r")
	term.wait("─ Meter 213 ─", "Overview")
	// the section before the JSON
	term.send("v\x1b[Z")
	term.wait("No external IDs")
	term.send("n")
	term.wait("New external ID of Meter 213")
	term.send("e2e-serial 01\r")
	term.wait("Add the external ID e2e-serial 01 to Meter 213?")
	term.send("y")
	term.wait("✓ Added the external ID", "IDs 1")
	term.snap("c01-external-ids")
	if got := externalIDs(t, id); !strings.Contains(got, "c8y_Serial,e2e-serial 01") {
		t.Error(got)
	}
	term.send("D")
	term.wait("Remove the external ID e2e-serial 01 from Meter 213?", "registered as a new one")
	term.snap("c02-remove-external-id")
	term.send("y")
	term.wait("✓ Removed the external ID", "No external IDs")
	if got := externalIDs(t, id); strings.Contains(got, "e2e-serial") {
		t.Error(got)
	}
	term.send("u")
	term.wait("Undo: add the external ID e2e-serial 01")
	term.send("y")
	term.wait("✓ Added the external ID", "IDs 1")
	if got := externalIDs(t, id); !strings.Contains(got, "e2e-serial 01") {
		t.Error(got)
	}
	term.send("q")
	term.waitExit()
}

func childrenOf(t *testing.T, device string) string {
	t.Helper()
	return c8y(t, "devices", "children", "list", "--id", device, "--childType", "device", "--select", "name", "-o", "csv")
}

func TestE2EChildDevices(t *testing.T) {
	parallel(t)
	parent := deviceID(t, "Gateway 204")
	term := openAdmin(t, "", "admin")
	term.wait("Chiller 005")
	term.send("/gateway 204\r\r")
	term.wait("─ Gateway 204 ─", "Overview")
	term.send("v\x1b[Z\x1b[Z")
	term.wait("Child device", "Gateway 209", "    Chiller 215", "Children 6")
	term.snap("c03-children")
	// open the first child of the child, and come back
	term.send("\r")
	term.wait("Gateway 204 › Gateway 209", "Parent")
	term.snap("c04-child-page")
	term.esc()
	term.wait("Child device", "Children 6")

	term.send("+")
	term.wait("Add child devices to Gateway 204")
	term.send("meter 218")
	term.wait("Meter 218")
	term.esc() // clears the search
	term.esc()
	term.waitGone("Add child devices")
	term.send("+")
	term.wait("Add child devices to Gateway 204")
	term.send("pump 22")
	term.wait("Pump 221", "Pump 226")
	term.send("\t\t")
	term.wait("2 selected")
	term.send("\r")
	term.wait("Add 2 devices as child of Gateway 204?")
	term.snap("c05-add-children")
	term.send("y")
	term.wait("✓ Added 2 devices as child of Gateway 204", "Children 8", "Pump 221")
	if got := childrenOf(t, parent); !strings.Contains(got, "Pump 221") {
		t.Error(got)
	}
	term.send("u")
	term.wait("Undo: remove 2 devices from the parent Gateway 204?", "not deleted")
	term.send("y")
	term.wait("✓ Removed 2 devices", "Children 6")
	if got := childrenOf(t, parent); strings.Contains(got, "Pump 221") {
		t.Error(got)
	}
	term.send("q")
	term.waitExit()
}

func TestE2ENewProfile(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "admin", "device-profiles")
	term.wait("Gateway line", "Standard pump")
	term.send("n")
	term.wait("New device profile")
	term.send("e2e profile\tdemo_Meter\t ")
	term.wait("Choose the firmware", "demo-os")
	term.send("\r ")
	term.wait("Choose the version", "4.2.1")
	term.send("\r ")
	term.wait("Choose the software", "nano")
	term.send("nano")
	term.waitGone("mosquitto")
	term.send("\r ")
	term.wait("Choose the configuration", "Test bench")
	term.send("\r")
	term.waitGone("Choose the configuration")
	term.snap("c06-new-profile-form")
	term.send("\r")
	term.wait("Choose the version of nano", "8.1")
	term.send("\r")
	term.wait("Create the device profile e2e profile?", "software nano", "firmware demo-os")
	term.snap("c07-new-profile")
	term.send("y")
	term.wait("✓ Created the device profile e2e profile")
	doc := c8y(t, "deviceprofiles", "list", "--name", "e2e profile", "--select", "c8y_DeviceProfile.**,c8y_Filter.type,type", "-o", "json", "-c")
	for _, want := range []string{`"type":"c8y_Profile"`, `"demo_Meter"`, `"softwareType":"apt"`, `"action":"install"`, `demo-os-`} {
		if !strings.Contains(doc, want) {
			t.Error(want, doc)
		}
	}
	term.send("/e2e\r")
	term.wait("Device profiles 1 ")
	term.send("+")
	term.wait("Choose the software", "htop")
	term.send("htop\r")
	term.wait("Choose the version of htop")
	term.send("\r")
	term.wait("Change the JSON of e2e profile?", `"htop"`)
	term.snap("c08-add-software")
	term.send("y")
	term.wait("✓ Changed", "htop 3.3.0")
	term.snap("c09-profile")
	term.send("-")
	term.wait("Remove from e2e profile")
	term.send("htop\r")
	term.wait("Change the JSON of e2e profile?")
	term.send("y")
	term.wait("✓ Changed")
	term.waitGone("htop 3.3.0")
	term.send("\r")
	term.wait("─ e2e profile ─", "Firmware", "nano", "Config")
	term.wait("Line 1 (tedge.toml)")
	term.snap("c10-profile-page")
	term.send("p")
	term.wait("Send e2e profile to (type demo_Meter)", "Meter 103")
	term.send("\r")
	term.wait("Apply the profile e2e profile", "Meter 003")
	term.snap("c11-send-profile")
	term.esc()
	term.send("q")
	term.waitExit()
}

func TestE2EUsage(t *testing.T) {
	parallel(t)
	term := openAdmin(t, "", "admin", "usage")
	term.wait("Whole period", "Requests", "Usage 31")
	term.snap("c12-usage")
	term.send("f")
	term.wait("Period", "last 30 days")
	term.send("\x1b[D\r")
	term.wait("Usage 8 ", "last 7 days")
	term.send("\r")
	term.wait("Created and updated", "All requests")
	term.snap("c13-usage-period")
	term.send("\x1b[6~\x1b[6~\x1b[6~")
	term.wait("Microservices", "smartrule")
	term.snap("c13-usage-end")
	term.esc()
	term.send(":usage by\r")
	term.wait("Usage by tenant 25", "Company", "Acme Works")
	term.snap("c14-usage-by-tenant")
	term.send("f")
	term.wait("Period")
	term.send("\x1b[C\x1b[C\x1b[C\r")
	term.wait("last month", "Usage by tenant 25")
	term.send("v")
	term.wait("peakDeviceCount")
	term.esc()
	term.send("q")
	term.waitExit()
}
