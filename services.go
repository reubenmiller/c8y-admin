package main

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/tidwall/gjson"
)

const serviceFragment = "c8y_ServiceCommand"

// serviceCommands are the commands which a service can get, e.g. RESTART. It has none if it does not
// list the operation as supported. Without an own list, the platform uses these three
func serviceCommands(doc []byte) []string {
	if !slices.ContainsFunc(gjson.GetBytes(doc, "c8y_SupportedOperations").Array(), func(name gjson.Result) bool { return name.String() == serviceFragment }) {
		return nil
	}
	own := gjson.GetBytes(doc, "c8y_SupportedServiceCommands")
	if !own.IsArray() {
		return []string{"START", "STOP", "RESTART"}
	}
	var commands []string
	for _, command := range own.Array() {
		if name := command.String(); name != "" && !slices.Contains(commands, name) {
			commands = append(commands, name)
		}
	}
	return commands
}

// commandName is how a command is shown: SAVE_SNAPSHOT is Save snapshot
func commandName(command string) string {
	name := []rune(strings.ToLower(strings.ReplaceAll(clean(command), "_", " ")))
	return strings.ToUpper(string(name[:1])) + string(name[1:])
}

func hasServiceCommands(row Row) bool { return len(serviceCommands(row.Doc)) > 0 }

var serviceAction = action{key: "s", label: "Start, stop or restart", when: hasServiceCommands, offered: true,
	why: "does not list " + serviceFragment + " as a supported operation",
	do: func(m *model, rows []Row) tea.Cmd {
		m.openMenu(quote(rows, "service"), m.serviceItems(rows))
		return nil
	}}

// serviceItems has one entry for each command of the services
func (m *model) serviceItems(rows []Row) []menuItem {
	var names []string
	able := map[string][]Row{}
	for _, row := range rows {
		for _, command := range serviceCommands(row.Doc) {
			if len(able[command]) == 0 {
				names = append(names, command)
			}
			able[command] = append(able[command], row)
		}
	}
	var items []menuItem
	for _, name := range names {
		note := ""
		if n := len(able[name]); n < len(rows) {
			note = fmt.Sprintf("%d of %d", n, len(rows))
		}
		items = append(items, menuItem{label: commandName(name), note: note, do: func() tea.Cmd {
			if m.anyBusy(servicesList, able[name]) {
				return m.notify(noticeInfo, "These are still being changed")
			}
			m.confirm(serviceJob(name, able[name]))
			return nil
		}})
	}
	return items
}

// serviceJob sends the command to the services themselves, not to their devices. The operation has
// the name of the service, so there is one command for each name
func serviceJob(command string, rows []Row) *job {
	j := &job{list: servicesList}
	at := map[[2]string]int{}
	for _, row := range rows {
		name, kind := gjson.GetBytes(row.Doc, "name").String(), gjson.GetBytes(row.Doc, "serviceType").String()
		i, ok := at[[2]string{name, kind}]
		if !ok {
			i = len(j.commands)
			at[[2]string{name, kind}] = i
			j.commands = append(j.commands, Command{Kind: sendOperation, List: servicesList, Label: commandName(command), Body: []field{
				{"description", marshal(commandName(command) + " " + name)},
				{serviceFragment, marshal(map[string]string{"command": command, "serviceName": name, "serviceType": kind})},
			}})
		}
		j.commands[i].Rows = append(j.commands[i].Rows, row)
	}
	return j
}

// servicesOld reads the status of the services again after a command
func (m *model) servicesOld() tea.Cmd {
	for _, d := range m.details {
		if part := d.parts[servicesSection]; part != nil {
			part.loaded = false
		}
	}
	p := m.pages[servicesList]
	if m.list == servicesList && p.loaded {
		return p.load()
	}
	p.old = p.loaded
	return nil
}
