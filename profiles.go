package main

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/tidwall/gjson"
)

// profileFragment has what a device profile installs
const profileFragment = "c8y_DeviceProfile"

// profileEntry is one thing which a profile installs
type profileEntry struct {
	kind  string // firmware, software or configuration
	name  string
	value string // the version, or the type of a configuration
	key   string // finds the entry again
}

func entryOf(kind string, item gjson.Result) profileEntry {
	name, value := item.Get("name").String(), item.Get("version").String()
	if kind == "configuration" {
		value = item.Get("type").String()
	}
	e := profileEntry{kind: kind, name: clean(name), value: clean(value), key: kind + "\n" + name + "\n" + value}
	if item.Get("action").String() == "delete" {
		e.value = strings.TrimSpace(e.value + " (is removed)")
	}
	return e
}

// text is the entry without its kind, e.g. nano 8.1
func (e profileEntry) text() string {
	if e.kind == "configuration" && e.value != "" {
		return e.name + " (" + e.value + ")"
	}
	return strings.TrimSpace(e.name + " " + e.value)
}

func profileEntries(doc []byte) []profileEntry {
	profile := gjson.GetBytes(doc, profileFragment)
	var found []profileEntry
	if firmware := profile.Get("firmware"); firmware.Get("name").Exists() {
		found = append(found, entryOf("firmware", firmware))
	}
	for _, kind := range []string{"software", "configuration"} {
		for _, item := range profile.Get(kind).Array() {
			found = append(found, entryOf(kind, item))
		}
	}
	return found
}

// softwareEntry and configurationEntry are what a profile has for a row of the repository
func softwareEntry(software, version Row) json.RawMessage {
	return marshal(struct {
		Name    string `json:"name"`
		Version string `json:"version"`
		URL     string `json:"url"`
		Type    string `json:"softwareType,omitempty"`
		Action  string `json:"action"`
	}{gjson.GetBytes(software.Doc, "name").String(), gjson.GetBytes(version.Doc, "c8y_Software.version").String(),
		gjson.GetBytes(version.Doc, "c8y_Software.url").String(), gjson.GetBytes(software.Doc, "softwareType").String(), "install"})
}

func firmwareEntry(firmware, version Row) json.RawMessage {
	return marshal(struct {
		Name    string `json:"name"`
		Version string `json:"version"`
		URL     string `json:"url"`
	}{gjson.GetBytes(firmware.Doc, "name").String(), gjson.GetBytes(version.Doc, "c8y_Firmware.version").String(),
		gjson.GetBytes(version.Doc, "c8y_Firmware.url").String()})
}

func configurationEntry(row Row) json.RawMessage {
	return marshal(struct {
		Name string `json:"name"`
		Type string `json:"type"`
		URL  string `json:"url"`
	}{gjson.GetBytes(row.Doc, "name").String(), gjson.GetBytes(row.Doc, "configurationType").String(), gjson.GetBytes(row.Doc, "url").String()})
}

func setField(all []field, name string, value json.RawMessage) []field {
	i := slices.IndexFunc(all, func(f field) bool { return f.name == name })
	if i < 0 {
		return append(all, field{name, value})
	}
	all[i].value = value
	return all
}

// addEntry adds software or a configuration. It replaces the one with the same name, or the
// configuration of the same type
func addEntry(profile []field, kind string, entry json.RawMessage) []field {
	same := "name"
	if kind == "configuration" && gjson.GetBytes(entry, "type").String() != "" {
		same = "type"
	}
	value := gjson.GetBytes(entry, same).String()
	old, _ := find(profile, kind)
	var list []json.RawMessage
	for _, item := range gjson.ParseBytes(old).Array() {
		if item.Get(same).String() != value {
			list = append(list, json.RawMessage(item.Raw))
		}
	}
	return setField(profile, kind, marshal(append(list, entry)))
}

// removeEntries takes the entries with these keys out of the profile
func removeEntries(profile []field, keys []string) []field {
	var out []field
	for _, f := range profile {
		switch f.name {
		case "firmware":
			if slices.Contains(keys, entryOf(f.name, gjson.ParseBytes(f.value)).key) {
				continue
			}
		case "software", "configuration":
			list := []json.RawMessage{}
			for _, item := range gjson.ParseBytes(f.value).Array() {
				if !slices.Contains(keys, entryOf(f.name, item).key) {
					list = append(list, json.RawMessage(item.Raw))
				}
			}
			f.value = marshal(list)
		}
		out = append(out, f)
	}
	return out
}

// changeProfile changes c8y_DeviceProfile the same way as the editor does: the differences are
// shown before, and it can be undone
func (m *model) changeProfile(row Row, change func([]field) []field) tea.Cmd {
	backend := m.backend
	return func() tea.Msg {
		var before, after []byte
		doc, err := backend.Doc(profilesList, row.ID)
		if err == nil {
			before, err = editable(profilesList, doc)
		}
		if err == nil {
			all, _ := fields(before)
			old, _ := find(all, profileFragment)
			profile, _ := fields(old)
			after = pretty(object(setField(all, profileFragment, object(change(profile)))))
		}
		return editedMsg{draft: draft{list: profilesList, row: row, before: before, text: before}, text: after, err: err}
	}
}

// chooseVersions asks for the version of each software, one after the other. Escape goes back
func (m *model) chooseVersions(software []Row, back popup, chosen []json.RawMessage, done func([]json.RawMessage) tea.Cmd) tea.Cmd {
	m.popup = back
	if len(software) == 0 {
		m.popup = noPopup
		return done(chosen)
	}
	first := software[0]
	group := byID(first)
	return m.pickRows("Choose the version of "+first.Title, softwareVersionsList, &group, false, "", func(rows []Row) tea.Cmd {
		return m.chooseVersions(software[1:], back, append(chosen, softwareEntry(first, rows[0])), done)
	})
}

func addSoftwareToProfile(m *model, rows []Row) tea.Cmd {
	return m.pickRows("Choose the software", softwareList, nil, true, "", func(software []Row) tea.Cmd {
		return m.chooseVersions(software, noPopup, nil, func(entries []json.RawMessage) tea.Cmd {
			return m.changeProfile(rows[0], func(profile []field) []field {
				for _, entry := range entries {
					profile = addEntry(profile, "software", entry)
				}
				return profile
			})
		})
	})
}

// firmwareFields choose a firmware and one of its versions
func firmwareFields(needed bool) []formField {
	fields := []formField{{name: "firmware", label: "Firmware", kind: rowsField, from: firmwareList, needed: needed},
		{name: "version", label: "Version", kind: rowsField, from: firmwareVersionsList, needed: needed, of: "firmware",
			query: func(f *form) (*Group, error) {
				row := f.row("firmware")
				if row.ID == "" {
					return nil, errors.New("first choose the firmware")
				}
				group := byID(row)
				return &group, nil
			}}}
	if !needed {
		fields[0].hint, fields[1].hint = "none", "none"
	}
	return fields
}

func setProfileFirmware(m *model, rows []Row) tea.Cmd {
	m.ask(form{title: "Firmware of " + rows[0].Title, fields: firmwareFields(true), done: func(f *form) tea.Cmd {
		entry := firmwareEntry(f.row("firmware"), f.row("version"))
		return m.changeProfile(rows[0], func(profile []field) []field { return setField(profile, "firmware", entry) })
	}})
	return nil
}

func addConfigurationToProfile(m *model, rows []Row) tea.Cmd {
	return m.pickRows("Choose the configurations", configurationList, nil, true, "", func(picked []Row) tea.Cmd {
		return m.changeProfile(rows[0], func(profile []field) []field {
			for _, row := range picked {
				profile = addEntry(profile, "configuration", configurationEntry(row))
			}
			return profile
		})
	})
}

func removeFromProfile(m *model, rows []Row) tea.Cmd {
	var entries []Row
	for _, e := range profileEntries(rows[0].Doc) {
		entries = append(entries, Row{ID: e.key, Title: e.name, Name: strings.TrimSpace(e.kind + "  " + e.value)})
	}
	if len(entries) == 0 {
		return m.notify(noticeInfo, rows[0].Title+" is empty")
	}
	return m.pickOf("Remove from "+rows[0].Title, softwareList, entries, true, func(picked []Row) tea.Cmd {
		var keys []string
		for _, row := range picked {
			keys = append(keys, row.ID)
		}
		return m.changeProfile(rows[0], func(profile []field) []field { return removeEntries(profile, keys) })
	})
}

// sendProfile lets the user choose devices for a profile. A profile for one type of device is only
// offered for these
func sendProfile(m *model, rows []Row) tea.Cmd {
	profile, title, filter := rows[0], "Send "+rows[0].Title+" to", map[string]string{}
	if kind := gjson.GetBytes(profile.Doc, "c8y_Filter.type").String(); kind != "" {
		filter["type"] = kind
		title += " (type " + clean(kind) + ")"
	}
	return m.pickFiltered(title, devicesList, nil, filter, true, "", func(devices []Row) tea.Cmd {
		m.opTarget = opTarget{rows: devices}
		return m.applyProfile(profile)
	})
}

func newProfile(m *model, _ []Row) tea.Cmd {
	fields := append([]formField{{name: "name", label: "Name", needed: true}, {name: "deviceType", label: "Device type", hint: "any device"}}, firmwareFields(false)...)
	fields = append(fields,
		formField{name: "software", label: "Software", kind: rowsField, from: softwareList, many: true, hint: "none"},
		formField{name: "configuration", label: "Configuration", kind: rowsField, from: configurationList, many: true, hint: "none"})
	m.ask(form{title: "New device profile", fields: fields, note: "The version of each software is asked for next.", done: func(f *form) tea.Cmd {
		firmware, version := f.row("firmware"), f.row("version")
		if firmware.ID != "" && version.ID == "" {
			m.popup, f.err = formPopup, "Choose the version of the firmware"
			return nil
		}
		name, kind, configurations := f.value("name"), f.value("deviceType"), f.field("configuration").picked
		return m.chooseVersions(f.field("software").picked, formPopup, nil, func(software []json.RawMessage) tea.Cmd {
			var profile []field
			if version.ID != "" {
				profile = setField(profile, "firmware", firmwareEntry(firmware, version))
			}
			for _, entry := range software {
				profile = addEntry(profile, "software", entry)
			}
			for _, row := range configurations {
				profile = addEntry(profile, "configuration", configurationEntry(row))
			}
			body := object([]field{{profileFragment, object(profile)}})
			args := []string{"deviceprofiles", "create", "--name", placeholder}
			if kind != "" {
				args = append(args, "--deviceType", kind)
			}
			c := create("device profile", name, append(args, "--data", string(body)))
			if kind != "" {
				c.Facts = [][2]string{{"Device type", kind}}
			}
			for _, e := range profileEntries(body) {
				c.Preview = append(c.Preview, "+"+e.kind+" "+e.text())
			}
			m.complete(profilesList, &c)
			m.confirm(&job{list: profilesList, commands: []Command{c}})
			return nil
		})
	}})
	return nil
}
