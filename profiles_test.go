package main

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

const standardProfile = `{"id":"5","name":"Standard","type":"c8y_Profile","c8y_Filter":{},"c8y_DeviceProfile":{` +
	`"firmware":{"name":"os","version":"1.0","url":"https://x/os"},` +
	`"software":[{"name":"nano","version":"7.2","url":"u","action":"install"}],"configuration":[{"name":"Line 1","type":"tedge.toml","url":"c"}]}}`

func startProfiles(t *testing.T, mode string) (*fakeBackend, *model) {
	t.Helper()
	b, m := startList(t, profilesList, mode, standardProfile)
	b.lists[softwareList] = map[string]string{"20": `{"id":"20","name":"htop","softwareType":"apt"}`}
	b.lists[softwareVersionsList] = map[string]string{"21": `{"id":"21","c8y_Software":{"version":"3.3","url":"https://x/htop"}}`}
	b.lists[firmwareList] = map[string]string{"30": `{"id":"30","name":"os"}`}
	b.lists[firmwareVersionsList] = map[string]string{"31": `{"id":"31","c8y_Firmware":{"version":"2.0","url":"https://x/os2"}}`}
	b.lists[configurationList] = map[string]string{"40": `{"id":"40","name":"Line 2","configurationType":"tedge.toml","url":"https://x/c2"}`}
	return b, m
}

func TestProfileIsReadable(t *testing.T) {
	_, m := startProfiles(t, "dev")
	wantText(t, m, "Firmware", "os 1.0", "Software", "nano 7.2", "Config", "Line 1 (tedge.toml)")
	for _, size := range [][2]int{{80, 24}, {140, 40}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		fits(t, m, size[0])
	}
}

func TestAddSoftwareToAProfile(t *testing.T) {
	b, m := startProfiles(t, "dev")
	press(m, "+")
	wantText(t, m, "Choose the software", "htop")
	press(m, "enter")
	wantText(t, m, "Choose the version of htop")
	press(m, "enter")
	wantText(t, m, "Change the JSON of Standard?", `"htop"`)
	press(m, "y")
	want := `inventory update --id 5 --data {"c8y_DeviceProfile":{"firmware":{"name":"os","version":"1.0","url":"https://x/os"},` +
		`"software":[{"name":"nano","version":"7.2","url":"u","action":"install"},{"name":"htop","version":"3.3","url":"https://x/htop","softwareType":"apt","action":"install"}],` +
		`"configuration":[{"name":"Line 1","type":"tedge.toml","url":"c"}]}} --force`
	wantRan(t, b, want)
}

func TestFirmwareAndConfigurationOfAProfile(t *testing.T) {
	b, m := startProfiles(t, "dev")
	press(m, "x / f i r m enter")
	wantText(t, m, "Firmware of Standard")
	press(m, "space enter space enter enter")
	wantText(t, m, "Change the JSON", `"2.0"`)
	press(m, "y x / a d d space a space c enter enter")
	wantText(t, m, "Change the JSON", `"Line 2"`)
	press(m, "y")
	if len(b.ran) != 2 || !strings.Contains(b.ran[1], `"configuration":[{"name":"Line 2","type":"tedge.toml","url":"https://x/c2"}]`) {
		t.Errorf("%q", b.ran)
	}
}

func TestRemoveFromAProfile(t *testing.T) {
	b, m := startProfiles(t, "dev")
	press(m, "-")
	wantText(t, m, "Remove from Standard", "nano", "Line 1", "os")
	press(m, "n a n o enter")
	wantText(t, m, "Change the JSON")
	press(m, "y")
	if len(b.ran) != 1 || !strings.Contains(b.ran[0], `"software":[],`) || !strings.Contains(b.ran[0], `"firmware"`) {
		t.Errorf("%q", b.ran)
	}
}

func TestNewProfile(t *testing.T) {
	b, m := startProfiles(t, "dev")
	// name, type, firmware and version, software
	press(m, "n P tab X tab space enter space enter space enter tab enter")
	wantText(t, m, "Choose the version of htop")
	press(m, "esc") // back to the form, with what was chosen
	wantText(t, m, "New device profile", "htop", "os")
	press(m, "enter enter")
	wantText(t, m, "Create the device profile P?", "firmware os 2.0", "software htop 3.3", "Device type")
	press(m, "y")
	wantRan(t, b, `deviceprofiles create --name P --deviceType X --data {"c8y_DeviceProfile":{"firmware":{"name":"os","version":"2.0","url":"https://x/os2"},`+
		`"software":[{"name":"htop","version":"3.3","url":"https://x/htop","softwareType":"apt","action":"install"}]}} --force`)
}

func TestSendAProfile(t *testing.T) {
	b, m := startProfiles(t, "dev")
	b.operations = map[string]string{"op101": `{"status":"SUCCESSFUL"}`}
	press(m, "p")
	wantText(t, m, "Send Standard to", "Pump 1")
	press(m, "enter")
	wantText(t, m, "Apply the profile Standard")
	lacksText(t, m, "profileId")
	press(m, "y")
	if len(b.ran) != 1 || !strings.HasPrefix(b.ran[0], "operations create --device 101 --data ") || !strings.Contains(b.ran[0], `"profileId":"5"`) {
		t.Errorf("%q", b.ran)
	}
}

func TestReadOnlyProfiles(t *testing.T) {
	b, m := startProfiles(t, "prod")
	for _, key := range []string{"n", "p", "+", "-"} {
		press(m, key)
		wantText(t, m, "Read-only session")
	}
	wantRan(t, b)
}
