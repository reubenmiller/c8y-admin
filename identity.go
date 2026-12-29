package main

import (
	"net/url"

	tea "charm.land/bubbletea/v2"
	"github.com/tidwall/gjson"
)

// serialType is the usual type of an external ID
const serialType = "c8y_Serial"

func identitySpec() sectionSpec {
	return sectionSpec{empty: "No external IDs. A device is found by them, e.g. by its serial number",
		read: readIdentities, line: (*model).identityLine, menu: (*model).identityMenu, slow: true}
}

func readIdentities(b Backend, device string, _ []byte) ([]Item, error) {
	body, err := b.Read("/identity/globalIds/"+url.PathEscape(device)+"/externalIds", url.Values{"pageSize": {"2000"}})
	var items []Item
	for _, doc := range gjson.GetBytes(body, "externalIds").Array() {
		id, kind := doc.Get("externalId").String(), doc.Get("type").String()
		items = append(items, Item{ID: kind + " " + id, Title: clean(id), Kind: clean(kind), Doc: []byte(doc.Raw)})
	}
	return items, err
}

// identityLine is one external ID, or the names of the columns
func (m *model) identityLine(item *Item, cursor bool, width int) string {
	kind := max(12, min(36, width*32/100))
	name := max(8, width-kind-4)
	if item == nil {
		return m.tableNames(width, cell{text: "External ID", wide: name}, cell{text: "Type", wide: kind})
	}
	return m.tableLine(cursor, width, cell{text: item.Title, wide: name}, cell{text: item.Kind, wide: kind, style: fg(m.theme.info)})
}

// identityCommand creates or removes an external ID of the device
func identityCommand(device Row, kind, id string, create bool) Command {
	name := clean(id)
	// "=" so that a value can't be read as something else
	c := Command{Do: []string{"identity", "create", "--device", device.ID, "--type=" + kind, "--name=" + id}, Rows: []Row{device},
		Facts: [][2]string{{"Type", clean(kind)}, {"External ID", clean(id)}}, Say: "Add the external ID " + name + " to %s", Past: "Added the external ID " + name + " to %s", Sign: symAdd}
	if !create {
		c.Do = []string{"identity", "delete", "--type=" + kind, "--name=" + id}
		c.Say, c.Past, c.Sign = "Remove the external ID "+name+" from %s", "Removed the external ID "+name+" from %s", symRemove
		c.Warn = "The device can't be found by it any more. A device which connects with it is registered as a new one."
	}
	return c
}

func (m *model) identityMenu(selected *Item) []menuItem {
	device := m.open.row
	add := menuItem{key: "n", label: "Add an external ID", short: "add", do: func() tea.Cmd {
		m.ask(form{title: "New external ID of " + device.Title, fields: []formField{
			{name: "type", label: "Type", needed: true, value: serialType},
			{name: "id", label: "External ID", needed: true, hint: "e.g. the serial number"},
		}, at: 1, done: func(f *form) tea.Cmd {
			c := identityCommand(device, f.value("type"), f.value("id"), true)
			if m.session.canDelete() {
				c.Back = []Command{identityCommand(device, f.value("type"), f.value("id"), false)}
			}
			return m.run(devicesList, c)
		}})
		return nil
	}}
	if selected == nil {
		return []menuItem{add}
	}
	doc := gjson.ParseBytes(selected.Doc)
	id, kind := doc.Get("externalId").String(), doc.Get("type").String()
	return []menuItem{{key: "y", label: "Copy the external ID", short: "copy", reads: true, do: func() tea.Cmd { return m.copied(id, "") }},
		add,
		{key: "D", label: "Remove", short: "remove", deletes: true, do: func() tea.Cmd {
			c := identityCommand(device, kind, id, false)
			c.Back = []Command{identityCommand(device, kind, id, true)}
			return m.run(devicesList, c)
		}}}
}
