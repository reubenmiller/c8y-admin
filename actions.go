package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/tidwall/gjson"
)

type actionKind int

const (
	forRows actionKind = iota
	forOne             // only one row
	forNone            // needs no row, e.g. to create one
)

// action is one entry in the menu of a list
type action struct {
	key, label string
	kind       actionKind
	reads      bool           // changes nothing, so it is possible in each mode
	deletes    bool           // needs a mode which can delete
	quiet      bool           // is only in the menu, not in the line with the keys
	when       func(Row) bool // rows which can have it. The others are left out
	why        string         // why a row can't have it
	offered    bool           // the line with the keys only has it if the row can have it
	do         func(m *model, rows []Row) tea.Cmd
}

// change returns an action which only needs a confirmation
func change(l list, key, label string, when func(Row) bool, command func(rows []Row) Command) action {
	return action{key: key, label: label, when: when, do: func(m *model, rows []Row) tea.Cmd {
		return m.run(l, command(rows))
	}}
}

// remove returns the action which deletes rows
func remove(l list, args []string, warn string) action {
	return action{key: "D", label: "Delete", deletes: true, do: func(m *model, rows []Row) tea.Cmd {
		return m.run(l, deletion(l, rows, args, warn))
	}}
}

func deletion(l list, rows []Row, args []string, warn string) Command {
	text := "This can't be undone."
	if warn != "" {
		text = warn + " " + text
	}
	return Command{Do: args, Rows: rows, Say: "Delete %s", Past: "Deleted %s", Sign: symRemove, Gone: true, Warn: text,
		Want: func(_ []byte, exists bool) bool { return !exists }}
}

// run shows the dialog for commands of one list
func (m *model) run(l list, commands ...Command) tea.Cmd {
	for i := range commands {
		m.complete(l, &commands[i])
	}
	if first := &commands[0]; first.New && m.form != nil {
		// what the user typed. The name is in the title
		for i, f := range m.form.fields {
			if value := f.text(); i > 0 && value != "" && (f.kind != rowsField || len(commands) == 1) {
				first.Facts = append(first.Facts, [2]string{f.label, value})
			}
		}
	}
	m.confirm(&job{list: l, commands: commands})
	return nil
}

func (m *model) complete(l list, c *Command) {
	c.List = l
	// it is not known how a tenant handles several changes of one role at the same time
	if len(c.Rows) > 1 && c.Kind == doAction && c.Do[0] != "userroles" {
		c.Workers = m.session.Workers
	}
	for i := range c.Back {
		m.complete(l, &c.Back[i])
	}
}

// has returns a check for one value of the JSON
func has(path, value string) func([]byte, bool) bool {
	return func(doc []byte, exists bool) bool { return exists && gjson.GetBytes(doc, path).String() == value }
}

// byValue groups rows by an old value, to take a change back. Rows without a value are left out
func byValue(rows []Row, path string) (values []string, groups map[string][]Row) {
	groups = map[string][]Row{}
	for _, row := range rows {
		value := gjson.GetBytes(row.Doc, path)
		if !value.Exists() {
			continue
		}
		if len(groups[value.String()]) == 0 {
			values = append(values, value.String())
		}
		groups[value.String()] = append(groups[value.String()], row)
	}
	return values, groups
}

// setValue changes one value of rows, which can be taken back
func setValue(rows []Row, path, value string, args []string, say, past string) Command {
	cmd := func(rows []Row, value, say, past string) Command {
		return Command{Do: append(slices.Clone(args), value), Rows: rows, Say: say, Past: past, Sign: symAdd, Want: has(path, value)}
	}
	c := cmd(rows, value, say, past)
	values, groups := byValue(rows, path)
	for _, old := range values {
		if old != value {
			label := strings.ToLower(strings.ReplaceAll(old, "_", " "))
			c.Back = append(c.Back, cmd(groups[old], old, "Set %s to "+label, "Set %s to "+label))
		}
	}
	return c
}

func value(path string) func(Row) string {
	return func(row Row) string { return gjson.GetBytes(row.Doc, path).String() }
}

func isValue(path string, values ...string) func(Row) bool {
	return func(row Row) bool { return slices.Contains(values, gjson.GetBytes(row.Doc, path).String()) }
}

func not(f func(Row) bool) func(Row) bool { return func(row Row) bool { return !f(row) } }

// typed adds a flag for each field of a form which has a value
func typed(f *form, args []string, names ...string) []string {
	for _, name := range names {
		if value := f.value(name); value != "" {
			args = append(args, "--"+name, value)
		}
	}
	return args
}

// create returns the command for a new row. The name goes to the placeholder
func create(noun, name string, args []string) Command {
	return Command{Do: args, Rows: []Row{{ID: name, Title: name}}, New: true, Sign: symAdd,
		Say: "Create the " + noun + " %s", Past: "Created the " + noun + " %s"}
}

var yesNo = []option{{"", "no"}, {"true", "yes"}}

// edit is the action which changes the JSON in the editor
func editAction(l list, key string) action {
	return action{key: key, label: "Edit JSON", do: func(m *model, rows []Row) tea.Cmd { return m.startEdit(l, rows, "") }}
}

// rename changes one text of a row. more are flags with other values which the server needs too
func rename(l list, args []string, flag, field, label string, more ...string) action {
	return action{label: label, kind: forOne, quiet: true, do: func(m *model, rows []Row) tea.Cmd {
		old := gjson.GetBytes(rows[0].Doc, field).String()
		m.ask(form{title: label + " of " + rows[0].Title, fields: []formField{{name: "value", label: label, value: old, needed: true}},
			done: func(f *form) tea.Cmd {
				if f.value("value") == old {
					return m.notify(noticeInfo, "Nothing was changed")
				}
				say := "Change the " + strings.ToLower(label) + " of %s to " + f.value("value")
				args := slices.Clone(args)
				for i := 0; i+1 < len(more); i += 2 {
					args = append(args, more[i], gjson.GetBytes(rows[0].Doc, more[i+1]).String())
				}
				c := setValue(rows, field, f.value("value"), append(args, flag), say, "Changed"+strings.TrimPrefix(say, "Change"))
				return m.run(l, c)
			}})
		return nil
	}}
}

// goTo opens another list, limited to one row of this one
func goTo(key, label string, l list, only func(Row) Group) action {
	return action{key: key, label: label, kind: forOne, reads: true, quiet: true, do: func(m *model, rows []Row) tea.Cmd {
		group := only(rows[0])
		return m.drill(l, &group)
	}}
}

func byID(row Row) Group { return Group{ID: row.ID, Name: row.Title} }

var ofDevice = action{key: "g", label: "Go to the device", kind: forOne, reads: true, do: func(m *model, rows []Row) tea.Cmd {
	row := rows[0]
	if row.Source == "" {
		return m.notify(noticeInfo, "There is no device")
	}
	name := gjson.GetBytes(row.Doc, "source.name").String()
	if name == "" {
		name = gjson.GetBytes(row.Doc, "deviceName").String()
	}
	if name == "" {
		name = gjson.GetBytes(row.Doc, "additionParents.references.0.managedObject.name").String() // of a service
	}
	if name == "" {
		name = row.Source
	}
	m.openRow(devicesList, Row{ID: row.Source, Title: clean(name)}, overviewSection)
	return nil
}}

var shellAction = action{key: "s", label: "Shell command", do: func(m *model, rows []Row) tea.Cmd {
	return m.startOperation(opTarget{rows: rows}, true)
}}
var operationAction = action{key: "o", label: "Operation", do: func(m *model, rows []Row) tea.Cmd {
	return m.startOperation(opTarget{rows: rows}, false)
}}

func jsonAction(l list) action {
	return action{key: "v", label: "Show JSON", kind: forOne, reads: true, quiet: true, do: func(m *model, rows []Row) tea.Cmd {
		m.openRow(l, rows[0], jsonSection)
		return nil
	}}
}

// actionsOf returns the actions of a list, the most important ones first
func actionsOf(l list) []action {
	var found []action
	add := func(more ...action) { found = append(found, more...) }
	switch l {
	case devicesList:
		add(shellAction, operationAction, editAction(l, "e"),
			action{key: "+", label: "Add to a group", quiet: true, do: addToDeviceGroup},
			action{key: "-", label: "Remove from a group", quiet: true, do: removeFromDeviceGroup},
			rename(l, []string{"devices", "update", "--id", placeholder}, "--newName", "name", "Name"),
			action{label: "Set the availability interval", quiet: true, do: setInterval},
			goTo("", "Alarms in a list", alarmsList, byID), goTo("", "Events in a list", eventsList, byID),
			goTo("", "Operations in a list", operationsList, byID), goTo("", "Services in a list", servicesList, byID),
			goTo("", "Child devices", devicesList, byID),
			action{label: "Save this search as a smart group", kind: forNone, quiet: true, do: saveSearch},
			action{key: "D", label: "Delete", deletes: true, quiet: true, do: deleteDevices})
	case deviceGroupsList:
		add(action{key: "n", label: "New group", kind: forNone, do: newDeviceGroup},
			action{label: "New group inside this one", kind: forOne, quiet: true, do: newSubgroup},
			action{key: "o", label: "Bulk operation", kind: forOne, do: func(m *model, rows []Row) tea.Cmd {
				return m.startOperation(opTarget{rows: rows, group: true}, false)
			}},
			editAction(l, "e"), rename(l, []string{"devicegroups", "update", "--id", placeholder}, "--name", "name", "Name"),
			goTo("", "Alarms of the devices", alarmsList, byID), goTo("", "Events of the devices", eventsList, byID),
			remove(l, []string{"devicegroups", "delete", "--id", placeholder}, "The devices are not deleted."))
	case smartGroupsList:
		add(action{key: "n", label: "New smart group", kind: forNone, do: func(m *model, _ []Row) tea.Cmd { return newSmartGroup(m, "") }},
			editAction(l, "e"), rename(l, []string{"smartgroups", "update", "--id", placeholder}, "--query", "c8y_DeviceQueryString", "Query"),
			remove(l, []string{"smartgroups", "delete", "--id", placeholder}, "The devices are not deleted."))
	case alarmsList:
		status := func(key, label, status, past string) action {
			return change(l, key, label, not(isValue("status", status)), func(rows []Row) Command {
				return setValue(rows, "status", status, []string{"alarms", "update", "--id", placeholder, "--status"}, label+" %s", past+" %s")
			})
		}
		again := status("", "Set active again", "ACTIVE", "")
		again.quiet = true
		again.do = func(m *model, rows []Row) tea.Cmd {
			return m.run(l, setValue(rows, "status", "ACTIVE", []string{"alarms", "update", "--id", placeholder, "--status"}, "Set %s to active", "Set %s to active"))
		}
		add(status("m", "Acknowledge", "ACKNOWLEDGED", "Acknowledged"), status("l", "Clear", "CLEARED", "Cleared"), again,
			action{label: "Set the severity", quiet: true, do: setSeverity}, ofDevice)
	case eventsList:
		add(ofDevice, remove(l, []string{"events", "delete", "--id", placeholder}, ""))
		add(fileActions...)
	case operationsList:
		cancel := change(l, "l", "Cancel", isValue("status", "PENDING", "EXECUTING"), func(rows []Row) Command {
			return Command{Do: []string{"operations", "cancel", "--id", placeholder}, Rows: rows, Say: "Cancel %s", Past: "Canceled %s", Sign: symRemove,
				Want: has("status", "FAILED"), Warn: "The status is set to failed. A device which already works on it can go on."}
		})
		add(cancel, action{key: "t", label: "Send again", when: isValue("status", "FAILED", "SUCCESSFUL"), do: sendAgain}, ofDevice)
	case bulkOperationsList:
		stop := remove(l, []string{"bulkoperations", "delete", "--id", placeholder}, "Operations which were not created yet are not sent.")
		stop.label, stop.key = "Cancel", "l"
		stop.do = func(m *model, rows []Row) tea.Cmd {
			c := deletion(l, rows, []string{"bulkoperations", "delete", "--id", placeholder}, "Operations which were not created yet are not sent.")
			c.Say, c.Past = "Cancel %s", "Canceled %s"
			c.Want = func(doc []byte, exists bool) bool {
				return !exists || strings.HasPrefix(gjson.GetBytes(doc, "generalStatus").String(), "CANCEL")
			}
			return m.run(l, c)
		}
		add(stop)
	case registrationList:
		add(action{key: "n", label: "Register devices", kind: forNone, do: registerDevices},
			change(l, "m", "Accept", isValue("status", "PENDING_ACCEPTANCE"), func(rows []Row) Command {
				return Command{Do: []string{"deviceregistration", "approve", "--id", placeholder}, Rows: rows, Say: "Accept %s", Past: "Accepted %s",
					Sign: symAdd, Want: has("status", "ACCEPTED")}
			}),
			action{label: "Accept with a security token", kind: forOne, quiet: true, when: isValue("status", "PENDING_ACCEPTANCE"), do: acceptWithToken},
			remove(l, []string{"deviceregistration", "delete", "--id", placeholder}, ""))
	case servicesList:
		add(serviceAction, ofDevice, editAction(l, "e"), remove(l, []string{"inventory", "delete", "--id", placeholder}, ""))

	case softwareList:
		add(newPackage("software", l), newVersion("software", l, softwareVersionsList), editAction(l, "e"),
			remove(l, []string{"software", "delete", "--id", placeholder}, "All versions are deleted too."))
	case firmwareList:
		add(newPackage("firmware", l), newVersion("firmware", l, firmwareVersionsList), editAction(l, "e"),
			remove(l, []string{"firmware", "delete", "--id", placeholder}, "All versions are deleted too."))
	case softwareVersionsList:
		add(newVersionHere("software", l), editAction(l, "e"), remove(l, []string{"software", "versions", "delete", "--id", placeholder}, ""))
	case firmwareVersionsList:
		add(newVersionHere("firmware", l), editAction(l, "e"), remove(l, []string{"firmware", "versions", "delete", "--id", placeholder}, ""))
	case configurationList:
		add(action{key: "n", label: "New configuration", kind: forNone, do: newConfiguration}, editAction(l, "e"),
			remove(l, []string{"configuration", "delete", "--id", placeholder}, ""))
	case profilesList:
		add(action{key: "n", label: "New profile", kind: forNone, do: newProfile},
			action{key: "p", label: "Send to devices", kind: forOne, do: sendProfile},
			action{key: "+", label: "Add software", kind: forOne, do: addSoftwareToProfile},
			action{key: "-", label: "Remove an entry", kind: forOne, do: removeFromProfile},
			action{label: "Set the firmware", kind: forOne, quiet: true, do: setProfileFirmware},
			action{label: "Add a configuration", kind: forOne, quiet: true, do: addConfigurationToProfile},
			editAction(l, "e"), remove(l, []string{"deviceprofiles", "delete", "--id", placeholder}, ""))
	case filesList:
		add(action{key: "n", label: "Upload a file", kind: forNone, do: func(m *model, _ []Row) tea.Cmd {
			m.ask(form{title: "Upload a file", fields: []formField{{name: "file", label: "File", needed: true, hint: "path on this computer", check: isFile}},
				done: func(f *form) tea.Cmd {
					return m.run(l, create("file", homePath(f.value("file")), []string{"binaries", "create", "--file", placeholder}))
				}})
			return nil
		}}, remove(l, []string{"binaries", "delete", "--id", placeholder}, ""))
		add(binaryActions...)

	case usersList, deviceUsersList:
		add(action{key: "g", label: "Groups", do: func(m *model, _ []Row) tea.Cmd { return m.openPanel() }, reads: true},
			action{key: "e", label: "Enable", do: func(m *model, _ []Row) tea.Cmd { return m.setEnabled(true) }},
			action{key: "d", label: "Disable", do: func(m *model, _ []Row) tea.Cmd { return m.setEnabled(false) }})
		if l == usersList {
			add(action{key: "n", label: "New user", kind: forNone, do: newUser},
				action{key: "p", label: "Send a link to reset the password", quiet: true, do: func(m *model, rows []Row) tea.Cmd {
					return m.run(l, Command{Do: []string{"users", "resetUserPassword", "--id", placeholder}, Rows: rows, Sign: symAdd,
						Say: "Send %s a link to reset the password", Past: "Sent %s a link to reset the password"})
				}},
				action{label: "Ask for a new password at the next login", quiet: true, do: func(m *model, rows []Row) tea.Cmd {
					return m.run(l, Command{Do: []string{"users", "update", "--id", placeholder, "--shouldResetPassword"}, Rows: rows, Sign: symAdd,
						Say: "Ask %s for a new password at the next login", Past: "%s must set a new password at the next login", Want: has("shouldResetPassword", "true")})
				}},
				action{label: "Reset the second factor (TOTP)", quiet: true, do: func(m *model, rows []Row) tea.Cmd {
					return m.run(l, Command{Do: []string{"users", "revokeTOTPSecret", "--id", placeholder}, Rows: rows, Sign: symRemove,
						Say: "Reset the second factor of %s", Past: "Reset the second factor of %s", Warn: "They must set it up again at the next login."})
				}})
		}
		add(quietly(editAction(l, "")), quietly(remove(l, []string{"users", "delete", "--id", placeholder}, "")))
	case rolesList:
		add(action{key: "n", label: "New role", kind: forNone, do: func(m *model, _ []Row) tea.Cmd {
			m.ask(form{title: "New role", fields: []formField{{name: "name", label: "Name", needed: true}, {name: "description", label: "Description"}},
				done: func(f *form) tea.Cmd {
					return m.run(l, create("role", f.value("name"), typed(f, []string{"usergroups", "create", "--name", placeholder}, "description")))
				}})
			return nil
		}}, rename(l, []string{"usergroups", "update", "--id", placeholder}, "--name", "name", "Name"),
			rename(l, []string{"usergroups", "update", "--id", placeholder}, "--description", "description", "Description", "--name", "name"),
			remove(l, []string{"usergroups", "delete", "--id", placeholder}, "Its users lose the permissions of this role."))
	case permissionsList:
		add(action{key: "n", label: "Add permissions", kind: forNone, do: addPermissions},
			action{key: "D", label: "Remove", deletes: true, do: func(m *model, rows []Row) tea.Cmd {
				role := m.page().only
				if role == nil {
					return m.notify(noticeInfo, "Open the permissions of a role first")
				}
				c := permission("deleteRoleFromGroup", *role, rows, "Remove %s from "+role.Label(), "Removed %s from "+role.Label(), symRemove)
				c.Back = []Command{permission("addRoleToGroup", *role, rows, "Add %s to "+role.Label(), "Added %s to "+role.Label(), symAdd)}
				return m.run(l, c)
			}})

	case applicationsList:
		micro := isValue("type", "MICROSERVICE")
		add(change(l, "e", "Subscribe this tenant", micro, func(rows []Row) Command {
			return Command{Do: []string{"microservices", "enable", "--id", placeholder}, Rows: rows, Sign: symAdd, Say: "Subscribe this tenant to %s", Past: "Subscribed this tenant to %s"}
		}), change(l, "d", "Unsubscribe this tenant", micro, func(rows []Row) Command {
			return Command{Do: []string{"microservices", "disable", "--id", placeholder}, Rows: rows, Sign: symRemove, Say: "Unsubscribe this tenant from %s", Past: "Unsubscribed this tenant from %s"}
		}), remove(l, []string{"applications", "delete", "--id", placeholder}, ""))
	case tenantsList:
		add(action{key: "g", label: "Applications", reads: true, do: func(m *model, _ []Row) tea.Cmd { return m.openPanel() }},
			action{key: "n", label: "New tenant", kind: forNone, do: newTenant}, editAction(l, "e"),
			action{key: "+", label: "Activate", quiet: true, when: func(row Row) bool { return !row.On }, do: func(m *model, rows []Row) tea.Cmd { return m.run(l, suspend(rows, false)) }},
			action{key: "-", label: "Suspend", quiet: true, when: func(row Row) bool { return row.On }, do: func(m *model, rows []Row) tea.Cmd { return m.run(l, suspend(rows, true)) }},
			quietly(remove(l, []string{"tenants", "delete", "--id", placeholder}, "All data of the tenant is lost.")))
	case optionsList:
		add(action{key: "n", label: "New option", kind: forNone, do: newOption}, action{key: "e", label: "Change the value", kind: forOne, do: changeOption},
			action{key: "D", label: "Delete", deletes: true, do: func(m *model, rows []Row) tea.Cmd {
				var commands []Command
				categories, groups := byValue(rows, "category")
				for _, category := range categories {
					c := deletion(l, groups[category], []string{"tenantoptions", "delete", "--category", category, "--key", placeholder}, "")
					c.Input = value("key")
					commands = append(commands, c)
				}
				return m.run(l, commands...)
			}})
	case retentionList:
		add(action{key: "n", label: "New rule", kind: forNone, do: newRetentionRule}, action{key: "e", label: "Change the days", do: changeRetention},
			remove(l, []string{"retentionrules", "delete", "--id", placeholder}, ""))
	case certificatesList:
		status := func(key, label, status string) action {
			return change(l, key, label, not(isValue("status", status)), func(rows []Row) Command {
				return setValue(rows, "status", status, []string{"devicemanagement", "certificates", "update", "--id", placeholder, "--status"}, label+" %s", label+"d %s")
			})
		}
		auto := func(label, value string) action {
			a := change(l, "", label, not(isValue("autoRegistrationEnabled", value)), func(rows []Row) Command {
				c := Command{Do: []string{"devicemanagement", "certificates", "update", "--id", placeholder, "--autoRegistrationEnabled=" + value}, Rows: rows, Sign: symAdd,
					Say: label + " for %s", Past: label + " for %s: done", Want: has("autoRegistrationEnabled", value)}
				return c
			})
			a.quiet = true
			return a
		}
		add(status("e", "Enable", "ENABLED"), status("d", "Disable", "DISABLED"),
			action{key: "n", label: "New certificate", kind: forNone, do: newCertificate},
			auto("Turn on automatic registration", "true"), auto("Turn off automatic registration", "false"),
			remove(l, []string{"devicemanagement", "certificates", "delete", "--id", placeholder}, "Devices with this certificate can't connect any more."))
	case featuresList:
		set := func(on bool) func([]Row) Command {
			name, say, past, sign := "disable", "Disable %s", "Disabled %s", symRemove
			if on {
				name, say, past, sign = "enable", "Enable %s", "Enabled %s", symAdd
			}
			return func(rows []Row) Command {
				return Command{Do: []string{"features", name, "--key", placeholder}, Rows: rows, Say: say, Past: past, Sign: sign, Want: has("active", strconv.FormatBool(on))}
			}
		}
		both := func(on bool) func([]Row) Command {
			return func(rows []Row) Command { c := set(on)(rows); c.Back = []Command{set(!on)(rows)}; return c }
		}
		add(change(l, "e", "Enable", not(isValue("active", "true")), both(true)), change(l, "d", "Disable", isValue("active", "true"), both(false)))
	}
	return append(found, jsonAction(l), copyAction())
}

func quietly(a action) action { a.quiet = true; return a }

func suspend(rows []Row, on bool) Command {
	c := func(name, say, past, sign, status string) Command {
		return Command{Do: []string{"tenants", name, "--id", placeholder}, Rows: rows, Say: say, Past: past, Sign: sign, Want: has("status", status)}
	}
	off, active := c("disable", "Suspend %s", "Suspended %s", symRemove, "SUSPENDED"), c("enable", "Activate %s", "Activated %s", symAdd, "ACTIVE")
	off.Warn = "Its users and devices can't log in until it is active again."
	if on {
		off.Back = []Command{active}
		return off
	}
	active.Back = []Command{off}
	return active
}

// ---- start ----

// allowed returns why an action is not possible now, or nil
func (m *model) allowed(a action) tea.Cmd {
	switch {
	case a.reads:
		return nil
	case !m.session.canUpdate():
		return m.readOnly()
	case a.deletes && !m.session.canDelete():
		return m.notify(noticeError, fmt.Sprintf("Mode %s does not allow deleting", m.session.modeName()))
	}
	return nil
}

func (m *model) canDo(a action) bool {
	return a.reads || (m.session.canUpdate() && (!a.deletes || m.session.canDelete()))
}

func (m *model) start(l list, a action, rows []Row) tea.Cmd {
	if !m.canDo(a) {
		return m.allowed(a)
	}
	if a.kind == forNone {
		return a.do(m, nil)
	}
	if len(rows) == 0 {
		return nil
	}
	if a.when != nil {
		all := len(rows)
		first := rows[0].Title
		if rows = slices.DeleteFunc(slices.Clone(rows), not(a.when)); len(rows) == 0 {
			if a.why != "" && all == 1 {
				return m.notify(noticeInfo, first+" "+a.why)
			}
			return m.notify(noticeInfo, fmt.Sprintf("%s: not possible for %s", a.label, plural(all, l.noun())))
		}
	}
	if a.kind == forOne && len(rows) > 1 {
		return m.notify(noticeInfo, a.label+": only for one at a time")
	}
	if !a.reads && m.anyBusy(l, rows) {
		return m.notify(noticeInfo, "These are still being changed")
	}
	return a.do(m, rows)
}

// startKey starts the action of a key
func (m *model) startKey(l list, key string, rows []Row) (tea.Cmd, bool) {
	for _, a := range actionsOf(l) {
		if a.key == key {
			return m.start(l, a, rows), true
		}
	}
	return nil, false
}

// actionMenu shows everything which can be done with the rows
func (m *model) actionMenu(l list, rows []Row) tea.Cmd {
	var items []menuItem
	if l == servicesList && m.session.canUpdate() {
		items = m.serviceItems(rows)
	}
	for _, a := range actionsOf(l) {
		if l == servicesList && a.key == serviceAction.key {
			continue // each command has its own entry
		}
		if !m.canDo(a) || (a.kind != forNone && len(rows) == 0) || (a.kind == forOne && len(rows) > 1) {
			continue
		}
		note := ""
		if a.when != nil {
			n := 0
			for _, row := range rows {
				if a.when(row) {
					n++
				}
			}
			if n == 0 {
				continue
			}
			if n < len(rows) {
				note = fmt.Sprintf("%d of %d", n, len(rows))
			}
		}
		if a.kind == forNone && len(rows) > 0 {
			note = "without the selection"
		}
		items = append(items, menuItem{key: a.key, label: a.label, note: note, do: func() tea.Cmd { return m.start(l, a, rows) }})
	}
	if len(items) == 0 && !m.session.canUpdate() {
		return m.readOnly()
	}
	if len(items) == 0 {
		return m.notify(noticeInfo, "Nothing can be done here")
	}
	title := "Actions"
	if len(rows) > 0 {
		title = quote(rows, l.noun())
	}
	if !m.session.canUpdate() {
		title += " (read-only)" // so changes are missing
	}
	m.openMenu(title, items)
	return nil
}

// listMenu is the way to all lists
func (m *model) listMenu() {
	var items []menuItem
	for i, area := range areas {
		for _, l := range area.lists {
			if l.drill() {
				continue
			}
			items = append(items, menuItem{label: l.spec().title, note: areas[i].title, do: func() tea.Cmd { return m.show(l) }})
		}
	}
	m.openMenu("Go to", items)
}

// ---- devices ----

func inGroup(id string, wanted bool) func([]byte, bool) bool {
	return func(doc []byte, exists bool) bool {
		found := slices.ContainsFunc(gjson.GetBytes(doc, "assetParents.references.#.managedObject.id").Array(), func(v gjson.Result) bool { return v.String() == id })
		return exists && found == wanted
	}
}

func assignment(group Group, rows []Row, in bool) Command {
	args := []string{"devicegroups", "children", "assign", "--id", group.ID, "--child", placeholder, "--childType", "asset"}
	if in {
		return Command{Do: args, Rows: rows, Say: "Add %s to " + group.Label(), Past: "Added %s to " + group.Label(), Sign: symAdd, Want: inGroup(group.ID, true)}
	}
	args[2] = "unassign"
	return Command{Do: args, Rows: rows, Say: "Remove %s from " + group.Label(), Past: "Removed %s from " + group.Label(), Sign: symRemove, Want: inGroup(group.ID, false)}
}

func addToDeviceGroup(m *model, rows []Row) tea.Cmd {
	return m.pickRows("Add "+quote(rows, "device")+" to", deviceGroupsList, nil, false, "", func(groups []Row) tea.Cmd {
		group := byID(groups[0])
		// who is in the group already would be taken out by undo
		in := slices.DeleteFunc(slices.Clone(rows), func(row Row) bool { return !inGroup(group.ID, true)(row.Doc, true) })
		rows := without(rows, in)
		if len(rows) == 0 {
			return m.notify(noticeInfo, "Already in "+group.Label())
		}
		c := assignment(group, rows, true)
		c.Back = []Command{assignment(group, rows, false)}
		return m.run(devicesList, c)
	})
}

func removeFromDeviceGroup(m *model, rows []Row) tea.Cmd {
	apply := func(group Group) tea.Cmd {
		c := assignment(group, rows, false)
		c.Back = []Command{assignment(group, rows, true)}
		return m.run(devicesList, c)
	}
	if only := m.pages[devicesList].only; only != nil && only.Query == "" {
		return apply(*only)
	}
	return m.pickRows("Remove "+quote(rows, "device")+" from", deviceGroupsList, nil, false, "", func(groups []Row) tea.Cmd { return apply(byID(groups[0])) })
}

func isNumber(text string) error {
	if n, err := strconv.Atoi(text); err != nil || n < 0 {
		return errors.New("must be a whole number")
	}
	return nil
}

func isSeconds(text string) error {
	if n, err := strconv.ParseFloat(text, 64); err != nil || n < 0 || n > 1e6 {
		return errors.New("must be a number, e.g. 0.5")
	}
	return nil
}

func setInterval(m *model, rows []Row) tea.Cmd {
	m.ask(form{title: "Availability interval of " + quote(rows, "device"),
		fields: []formField{{name: "interval", label: "Minutes", needed: true, check: isNumber}},
		note:   "A device is unavailable if it sends nothing for this time. 0 is for maintenance.",
		done: func(f *form) tea.Cmd {
			n := f.value("interval")
			return m.run(devicesList, setValue(rows, "c8y_RequiredAvailability.responseInterval", n,
				[]string{"devices", "availability", "set", "--id", placeholder, "--interval"}, "Set the interval of %s to "+n+" minutes", "Set the interval of %s to "+n+" minutes"))
		}})
	return nil
}

func deleteDevices(m *model, rows []Row) tea.Cmd {
	m.ask(form{title: "Delete " + quote(rows, "device"), fields: []formField{
		{name: "cascade", label: "Child devices too", kind: choiceField, options: yesNo},
		{name: "withDeviceUser", label: "Device user too", kind: choiceField, options: yesNo, value: "true"},
	}, done: func(f *form) tea.Cmd {
		args := []string{"devices", "delete", "--id", placeholder}
		for _, name := range []string{"cascade", "withDeviceUser"} {
			if f.value(name) != "" {
				args = append(args, "--"+name)
			}
		}
		return m.run(devicesList, deletion(devicesList, rows, args, "The alarms, events and measurements are lost too."))
	}})
	return nil
}

// saveSearch creates a smart group from what the list shows now
func saveSearch(m *model, _ []Row) tea.Cmd {
	parts := m.pages[devicesList].query(1, 1).conditions()
	if len(parts) == 0 {
		return m.notify(noticeInfo, "First search or filter the devices")
	}
	return newSmartGroup(m, strings.Join(parts, " and "))
}

func newSmartGroup(m *model, query string) tea.Cmd {
	m.ask(form{title: "New smart group", fields: []formField{{name: "name", label: "Name", needed: true},
		{name: "query", label: "Query", needed: true, value: query, hint: "type eq 'c8y_Linux' and c8y_ActiveAlarmsStatus.critical gt 0"}},
		done: func(f *form) tea.Cmd {
			return m.run(smartGroupsList, create("smart group", f.value("name"), typed(f, []string{"smartgroups", "create", "--name", placeholder}, "query")))
		}})
	return nil
}

func newDeviceGroup(m *model, _ []Row) tea.Cmd {
	m.ask(form{title: "New device group", fields: []formField{{name: "name", label: "Name", needed: true}}, done: func(f *form) tea.Cmd {
		return m.run(deviceGroupsList, create("group", f.value("name"), []string{"devicegroups", "create", "--name", placeholder}))
	}})
	return nil
}

func newSubgroup(m *model, rows []Row) tea.Cmd {
	m.ask(form{title: "New group in " + rows[0].Title, fields: []formField{{name: "name", label: "Name", needed: true}}, done: func(f *form) tea.Cmd {
		body := object([]field{{"name", marshal(f.value("name"))}, {"type", json.RawMessage(`"c8y_DeviceSubgroup"`)}, {"c8y_IsDeviceGroup", json.RawMessage("{}")}})
		c := create("group", f.value("name"), []string{"devicegroups", "children", "create", "--id", rows[0].ID, "--childType", "asset", "--data", string(body)})
		c.Say, c.Past = c.Say+" in "+rows[0].Title, c.Past+" in "+rows[0].Title
		return m.run(deviceGroupsList, c)
	}})
	return nil
}

// ---- alarms and operations ----

func setSeverity(m *model, rows []Row) tea.Cmd {
	m.ask(form{title: "Severity of " + quote(rows, "alarm"), fields: []formField{{name: "severity", label: "Severity", kind: choiceField,
		value: gjson.GetBytes(rows[0].Doc, "severity").String(), options: options("CRITICAL", "MAJOR", "MINOR", "WARNING")}},
		done: func(f *form) tea.Cmd {
			to := f.value("severity")
			rows := slices.DeleteFunc(slices.Clone(rows), isValue("severity", to))
			if len(rows) == 0 {
				return m.notify(noticeInfo, "Nothing to change")
			}
			say := "Set %s to " + strings.ToLower(to)
			return m.run(alarmsList, setValue(rows, "severity", to, []string{"alarms", "update", "--id", placeholder, "--severity"}, say, say))
		}})
	return nil
}

// sendAgain creates the same operations again. There is one command for each content
func sendAgain(m *model, rows []Row) tea.Cmd {
	var commands []Command
	at := map[string]int{}
	for _, row := range rows {
		all, err := fields(row.Doc)
		if err != nil {
			continue
		}
		body := slices.DeleteFunc(all, func(f field) bool {
			return slices.Contains([]string{"id", "self", "deviceId", "deviceName", "agentId", "status", "creationTime", "lastUpdated",
				"failureReason", "bulkOperationId", "deviceExternalIDs", "delivery"}, f.name)
		})
		for i, f := range body {
			// the output of the last time
			if f.name == "c8y_Command" {
				body[i].value = marshal(map[string]string{"text": gjson.GetBytes(row.Doc, "c8y_Command.text").String()})
			}
		}
		key := string(object(body))
		i, ok := at[key]
		if !ok {
			i = len(commands)
			at[key] = i
			commands = append(commands, Command{Kind: sendOperation, List: devicesList, Label: operationTitle(row.Doc), Body: body})
		}
		name := gjson.GetBytes(row.Doc, "deviceName").String()
		if name == "" {
			name = row.Source
		}
		device := Row{ID: row.Source, Title: clean(name)}
		if !slices.ContainsFunc(commands[i].Rows, func(r Row) bool { return r.ID == device.ID }) {
			commands[i].Rows = append(commands[i].Rows, device)
		}
	}
	m.confirm(&job{list: devicesList, commands: commands})
	return nil
}

// ---- registration ----

func registerDevices(m *model, _ []Row) tea.Cmd {
	m.ask(form{title: "Register devices", fields: []formField{
		{name: "id", label: "Device IDs", needed: true, hint: "one or more, with commas between them"},
		{name: "group", label: "Group", kind: rowsField, from: deviceGroupsList, hint: "none"},
		{name: "type", label: "Type"},
	}, note: "Paste a list to register many devices. Accept them here when they have connected.", done: func(f *form) tea.Cmd {
		var rows []Row
		for id := range strings.FieldsFuncSeq(f.value("id"), func(r rune) bool { return strings.ContainsRune(",;\n\t", r) }) {
			if id = strings.TrimSpace(id); id != "" && !slices.ContainsFunc(rows, func(r Row) bool { return r.ID == id }) {
				rows = append(rows, Row{ID: id, Title: id})
			}
		}
		args := typed(f, []string{"deviceregistration", "register", "--id", placeholder}, "type")
		if group := f.row("group"); group.ID != "" {
			args = append(args, "--group", group.ID)
		}
		return m.run(registrationList, Command{Do: append(args, "--output", "json", "--compact"), Rows: rows, New: true, Sign: symAdd, Say: "Register %s", Past: "Registered %s"})
	}})
	return nil
}

func acceptWithToken(m *model, rows []Row) tea.Cmd {
	m.ask(form{title: "Accept " + rows[0].Title, fields: []formField{{name: "securityToken", label: "Security token", needed: true}}, done: func(f *form) tea.Cmd {
		return m.run(registrationList, Command{Do: typed(f, []string{"deviceregistration", "approve", "--id", placeholder}, "securityToken"), Rows: rows,
			Say: "Accept %s", Past: "Accepted %s", Sign: symAdd, Want: has("status", "ACCEPTED")})
	}})
	return nil
}

// ---- repository ----

func newPackage(kind string, l list) action {
	return action{key: "n", label: "New " + kind, kind: forNone, do: func(m *model, _ []Row) tea.Cmd {
		fields := []formField{{name: "name", label: "Name", needed: true}, {name: "description", label: "Description"}, {name: "deviceType", label: "Device type", hint: "all"}}
		names := []string{"description", "deviceType"}
		if kind == "software" {
			fields = append(fields, formField{name: "softwareType", label: "Software type", hint: "e.g. apt"})
			names = append(names, "softwareType")
		}
		m.ask(form{title: "New " + kind, fields: fields, done: func(f *form) tea.Cmd {
			return m.run(l, create(kind, f.value("name"), typed(f, []string{kind, "create", "--name", placeholder}, names...)))
		}})
		return nil
	}}
}

func newVersion(kind string, l, versions list) action {
	return action{key: "+", label: "New version", kind: forOne, do: func(m *model, rows []Row) tea.Cmd { return askVersion(m, kind, versions, byID(rows[0])) }}
}

func newVersionHere(kind string, l list) action {
	return action{key: "n", label: "New version", kind: forNone, do: func(m *model, _ []Row) tea.Cmd {
		if m.pages[l].only == nil {
			return m.notify(noticeInfo, "Open the versions of one package first")
		}
		return askVersion(m, kind, l, *m.pages[l].only)
	}}
}

func askVersion(m *model, kind string, l list, of Group) tea.Cmd {
	m.ask(form{title: "New version of " + of.Label(), fields: []formField{
		{name: "version", label: "Version", needed: true},
		{name: "url", label: "Address", hint: "https://..."},
		{name: "file", label: "or file", hint: "path on this computer, which is uploaded", check: isFile},
	}, done: func(f *form) tea.Cmd {
		args := []string{kind, "versions", "create", "--" + kind, of.ID, "--version", placeholder}
		switch {
		case f.value("url") == "" && f.value("file") == "", f.value("url") != "" && f.value("file") != "":
			m.popup, f.err = formPopup, "An address or a file is needed, and not both"
			return nil
		case f.value("file") != "":
			args = append(args, "--file", homePath(f.value("file")))
		default:
			args = append(args, "--url", f.value("url"))
		}
		c := create("version", f.value("version"), args)
		c.Say, c.Past = c.Say+" of "+of.Label(), c.Past+" of "+of.Label()
		return m.run(l, c)
	}})
	return nil
}

func newConfiguration(m *model, _ []Row) tea.Cmd {
	m.ask(form{title: "New configuration", fields: []formField{{name: "name", label: "Name", needed: true},
		{name: "configurationType", label: "Type", hint: "e.g. tedge.toml"}, {name: "deviceType", label: "Device type", hint: "all"},
		{name: "file", label: "File", needed: true, hint: "path on this computer", check: isFile}},
		done: func(f *form) tea.Cmd {
			args := typed(f, []string{"configuration", "create", "--name", placeholder}, "configurationType", "deviceType")
			return m.run(configurationList, create("configuration", f.value("name"), append(args, "--file", homePath(f.value("file")))))
		}})
	return nil
}

// ---- users ----

func isEmail(text string) error {
	if !strings.Contains(text, "@") {
		return errors.New("this is not an email address")
	}
	return nil
}

func newUser(m *model, _ []Row) tea.Cmd {
	m.ask(form{title: "New user", fields: []formField{{name: "userName", label: "User name", needed: true},
		{name: "email", label: "Email", needed: true, check: isEmail}, {name: "firstName", label: "First name"}, {name: "lastName", label: "Last name"},
		{name: "group", label: "Groups", kind: rowsField, from: rolesList, many: true, hint: "none"}},
		note: "The user gets an email with a link to set the password.", done: func(f *form) tea.Cmd {
			commands := []Command{create("user", f.value("userName"),
				typed(f, []string{"users", "create", "--userName", placeholder, "--sendPasswordResetEmail", "--enabled"}, "email", "firstName", "lastName"))}
			for _, group := range f.field("group").picked {
				c := create("user", f.value("userName"), []string{"userreferences", "addUserToGroup", "--group", group.ID, "--user", placeholder})
				c.Say, c.Past = "Add %s to "+group.Title, "added to "+group.Title
				commands = append(commands, c)
			}
			return m.run(usersList, commands...)
		}})
	return nil
}

func permission(name string, role Group, rows []Row, say, past, sign string) Command {
	return Command{Do: []string{"userroles", name, "--group", role.ID, "--role", placeholder}, Rows: rows, Say: say, Past: past, Sign: sign}
}

func addPermissions(m *model, _ []Row) tea.Cmd {
	p := m.page()
	if p.only == nil {
		return m.notify(noticeInfo, "Open the permissions of a role first")
	}
	role, have := *p.only, slices.Clone(p.all)
	return m.pickRows("Add permissions to "+role.Label(), permissionsList, nil, true, "", func(rows []Row) tea.Cmd {
		if rows = without(rows, have); len(rows) == 0 {
			return m.notify(noticeInfo, "The role has them already")
		}
		c := permission("addRoleToGroup", role, rows, "Add %s to "+role.Label(), "Added %s to "+role.Label(), symAdd)
		if m.session.canDelete() {
			c.Back = []Command{permission("deleteRoleFromGroup", role, rows, "Remove %s from "+role.Label(), "Removed %s from "+role.Label(), symRemove)}
		}
		return m.run(permissionsList, c)
	})
}

// ---- tenant ----

func newTenant(m *model, _ []Row) tea.Cmd {
	m.ask(form{title: "New tenant", fields: []formField{{name: "name", label: "Company", needed: true}, {name: "domain", label: "Domain", needed: true, hint: "acme.example.com"},
		{name: "adminName", label: "Admin user", needed: true, value: "admin"}, {name: "adminEmail", label: "Admin email", needed: true, check: isEmail}},
		note: "The admin gets an email with a link to set the password.", done: func(f *form) tea.Cmd {
			return m.run(tenantsList, create("tenant", f.value("name"),
				typed(f, []string{"tenants", "create", "--name", placeholder, "--sendPasswordResetEmail"}, "domain", "adminName", "adminEmail")))
		}})
	return nil
}

func newOption(m *model, _ []Row) tea.Cmd {
	// most likely it belongs to the category at the cursor
	category, at := "", 0
	if p := m.page(); p.list == optionsList && p.cursor < len(p.shown) {
		category, at = branchOf(p.shown[p.cursor]), 1
	}
	m.ask(form{title: "New option", at: at, fields: []formField{{name: "category", label: "Category", needed: true, value: category}, {name: "key", label: "Key", needed: true}, {name: "value", label: "Value", needed: true}},
		note: "A key which starts with \"credentials.\" is stored encrypted.", done: func(f *form) tea.Cmd {
			return m.run(optionsList, create("option", f.value("key"), typed(f, []string{"tenantoptions", "create", "--key", placeholder}, "category", "value")))
		}})
	return nil
}

func changeOption(m *model, rows []Row) tea.Cmd {
	old := value("value")(rows[0])
	m.ask(form{title: "Value of " + rows[0].Title, fields: []formField{{name: "value", label: "Value", needed: true, value: old}}, done: func(f *form) tea.Cmd {
		c := setValue(rows, "value", f.value("value"), []string{"tenantoptions", "update", "--category", value("category")(rows[0]), "--key", placeholder, "--value"},
			"Change the value of %s", "Changed the value of %s")
		c.Input = value("key")
		for i := range c.Back {
			c.Back[i].Input, c.Back[i].Say = c.Input, "Set the value of %s back"
		}
		c.Preview = diff(old, f.value("value"))
		return m.run(optionsList, c)
	}})
	return nil
}

func newRetentionRule(m *model, _ []Row) tea.Cmd {
	m.ask(form{title: "New retention rule", fields: []formField{
		{name: "dataType", label: "Data", kind: choiceField, options: append([]option{{"*", "all"}}, options("ALARM", "AUDIT", "EVENT", "MEASUREMENT", "OPERATION")...), value: "*"},
		{name: "fragmentType", label: "Fragment", hint: "all"}, {name: "type", label: "Type", hint: "all"}, {name: "source", label: "Source", hint: "id of a device, or all"},
		{name: "maximumAge", label: "Days", needed: true, check: isNumber}},
		note: "Older data is deleted.", done: func(f *form) tea.Cmd {
			c := create("rule", strings.ToLower(f.value("dataType")), typed(f, []string{"retentionrules", "create"}, "dataType", "fragmentType", "type", "source", "maximumAge"))
			c.Say, c.Past = "Create a rule: delete data after "+f.value("maximumAge")+" days", "Created a rule: delete data after "+f.value("maximumAge")+" days"
			return m.run(retentionList, c)
		}})
	return nil
}

func changeRetention(m *model, rows []Row) tea.Cmd {
	m.ask(form{title: "Days for " + quote(rows, "rule"), fields: []formField{{name: "maximumAge", label: "Days", needed: true, check: isNumber, value: value("maximumAge")(rows[0])}},
		note: "Older data is deleted.", done: func(f *form) tea.Cmd {
			c := setValue(rows, "maximumAge", f.value("maximumAge"), []string{"retentionrules", "update", "--id", placeholder, "--maximumAge"},
				"Keep the data of %s for "+f.value("maximumAge")+" days", "The data of %s is kept for "+f.value("maximumAge")+" days")
			c.Warn = "Data which was deleted by a shorter time does not come back."
			return m.run(retentionList, c)
		}})
	return nil
}

func newCertificate(m *model, _ []Row) tea.Cmd {
	m.ask(form{title: "New certificate", fields: []formField{{name: "name", label: "Name", needed: true}, {name: "file", label: "File", needed: true, hint: "certificate in the PEM format", check: isFile},
		{name: "auto", label: "Register devices", kind: choiceField, options: yesNo}},
		note: "Devices with a certificate which is signed by this one are trusted.", done: func(f *form) tea.Cmd {
			args := []string{"devicemanagement", "certificates", "create", "--name", placeholder, "--file", homePath(f.value("file"))}
			if f.value("auto") != "" {
				args = append(args, "--autoRegistrationEnabled")
			}
			return m.run(certificatesList, create("certificate", f.value("name"), args))
		}})
	return nil
}

// homePath replaces ~ as a shell does, as the text of a form does not go through one
func homePath(path string) string {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	return path
}

func isFile(path string) error {
	info, err := os.Stat(homePath(path))
	if err != nil {
		return errors.New("the file does not exist")
	}
	if info.IsDir() {
		return errors.New("this is a folder")
	}
	return nil
}
