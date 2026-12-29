package main

import (
	"net/url"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/tidwall/gjson"
	"golang.org/x/sync/errgroup"
)

const (
	// childLevels and childLimit limit the tree, as each device with children needs a request
	childLevels = 5
	childLimit  = 300
	// moreChildren is the Value of the first item if not all child devices were read
	moreChildren = "more"
)

func childrenSpec() sectionSpec {
	return sectionSpec{empty: "The device has no child devices", read: readChildren,
		line: (*model).childLine, menu: (*model).childMenu, slow: true}
}

// readChildren reads the tree of child devices level by level. Each device comes before its
// children, which are sorted by name
func readChildren(b Backend, device string, _ []byte) ([]Item, error) {
	seen := map[string]bool{device: true} // a device can be below itself
	below := map[string][]Item{}
	parents, more := []string{device}, false
	for level := 0; len(parents) > 0; level++ {
		refs, err := childRefs(b, parents)
		if err != nil {
			return nil, err
		}
		var ids []string
		parentOf, names := map[string]string{}, map[string]string{}
		for i, parent := range parents {
			for _, ref := range refs[i] {
				id := ref.Get("id").String()
				switch {
				case id == "" || seen[id]:
				case level == childLevels || len(seen) > childLimit:
					more = true
				default:
					seen[id] = true
					ids = append(ids, id)
					parentOf[id], names[id] = parent, ref.Raw
				}
			}
		}
		objects, err := readObjects(b, ids)
		if err != nil {
			return nil, err
		}
		parents = nil
		for _, id := range ids {
			raw := objects[id]
			if raw == "" {
				raw = names[id]
			}
			doc := gjson.Parse(raw)
			item := Item{ID: id, Title: text(doc, "name"), Kind: text(doc, "type"), Level: level, Doc: []byte(raw)}
			if item.Title == "" {
				item.Title = "(no name) " + id
			}
			below[parentOf[id]] = append(below[parentOf[id]], item)
			if children := doc.Get("childDevices.references"); !children.Exists() || len(children.Array()) > 0 {
				parents = append(parents, id)
			}
		}
	}
	var items []Item
	var add func(parent string)
	add = func(parent string) {
		slices.SortStableFunc(below[parent], func(a, b Item) int { return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)) })
		for _, item := range below[parent] {
			items = append(items, item)
			add(item.ID)
		}
	}
	add(device)
	if more && len(items) > 0 {
		items[0].Value = moreChildren
	}
	return items, nil
}

// childRefs returns the references to the children of each device
func childRefs(b Backend, devices []string) ([][]gjson.Result, error) {
	found := make([][]gjson.Result, len(devices))
	var tasks errgroup.Group
	tasks.SetLimit(maxReads)
	for i, id := range devices {
		tasks.Go(func() error {
			body, err := b.Read("/inventory/managedObjects/"+url.PathEscape(id)+"/childDevices", url.Values{"pageSize": {"2000"}, "withChildren": {"true"}})
			found[i] = gjson.GetBytes(body, "references.#.managedObject").Array()
			return err
		})
	}
	return found, tasks.Wait()
}

// readObjects reads many devices at once, as a reference often only has the id and the name
func readObjects(b Backend, ids []string) (map[string]string, error) {
	found := map[string]string{}
	if len(ids) == 0 {
		return found, nil
	}
	body, err := b.Read("/inventory/managedObjects", url.Values{"ids": {strings.Join(ids, ",")}, "pageSize": {strconv.Itoa(len(ids))}, "withChildren": {"true"}})
	for _, doc := range gjson.GetBytes(body, "managedObjects").Array() {
		found[doc.Get("id").String()] = doc.Raw
	}
	return found, err
}

// childLine is one child device, or the names of the columns
func (m *model) childLine(item *Item, cursor bool, width int) string {
	kind, status, alarms := max(10, min(24, width*18/100)), 13, max(12, min(34, width*28/100))
	if width < 66 {
		kind = 0
	}
	name := max(12, width-kind-status-alarms-6)
	if item == nil {
		title := "Child device"
		if items := m.pageItems(); len(items) > 0 && items[0].Value == moreChildren {
			title += "  (there are more: " + strconv.Itoa(childLevels) + " levels and " + strconv.Itoa(childLimit) + " devices are read)"
		}
		if ansi.StringWidth(title) > name {
			return m.tableNames(width, cell{text: title, wide: width - 3})
		}
		return m.tableNames(width, cell{text: title, wide: name}, cell{text: "Type", wide: kind}, cell{text: "Status", wide: status}, cell{text: "Active alarms", wide: alarms})
	}
	base, bar := lipgloss.NewStyle(), " "
	if cursor {
		base, bar = base.Background(m.theme.row), symBar
	}
	row := inventoryRow(devicesList, item.Doc)
	state := ""
	if row.State != "" {
		icon, style := symOff, fg(m.theme.bad)
		if row.On {
			icon, style = symOn, fg(m.theme.good)
		}
		state = style.Background(base.GetBackground()).Render(icon) + base.Render(" "+row.State)
	}
	line := base.Foreground(m.theme.accent).Render(bar) + base.Render(" "+pad(strings.Repeat("  ", item.Level)+item.Title, name)+" ")
	if kind > 0 {
		line += base.Foreground(m.theme.subtle).Render(pad(item.Kind, kind) + " ")
	}
	line += state + base.Render(strings.Repeat(" ", max(0, status-ansi.StringWidth(state))+1)) + m.alarmChips(row, alarms, base)
	return padStyled(line, width, base)
}

// parentOf returns the direct parent of the child device at an index: the one above it in the tree
func (m *model) parentOf(index int) Row {
	items := m.pageItems()
	for i := index - 1; i >= 0; i-- {
		if items[i].Level < items[index].Level {
			return inventoryRow(devicesList, items[i].Doc)
		}
	}
	return m.open.row
}

// childCommand assigns or unassigns child devices of parent. The tree of page changes too
func childCommand(page, parent Row, rows []Row, assign bool) Command {
	verb, say, past, sign := "assign", "Add %s as child of "+parent.Title, "Added %s as child of "+parent.Title, symAdd
	if !assign {
		verb, say, past, sign = "unassign", "Remove %s from the parent "+parent.Title, "Removed %s from the parent "+parent.Title, symRemove
	}
	c := Command{Do: []string{"devices", "children", verb, "--id", parent.ID, "--childType", "device", "--child", placeholder},
		Rows: rows, Say: say, Past: past, Sign: sign, Changes: []string{page.ID, parent.ID},
		Want: func(doc []byte, exists bool) bool {
			found := slices.ContainsFunc(gjson.GetBytes(doc, "deviceParents.references.#.managedObject.id").Array(), func(v gjson.Result) bool { return v.String() == parent.ID })
			return exists && found == assign
		}}
	if !assign {
		c.Note = "The device is not deleted."
	}
	return c
}

// addChildren lets the user choose devices. The device itself, the ones above it and the ones
// which are children already are left out
func (m *model) addChildren() tea.Cmd {
	page := m.open.row
	skip := map[string]bool{}
	for p := m.open; p != nil; p = p.back {
		skip[p.key.id] = true
	}
	if d := m.details[m.open.key]; d != nil {
		for _, id := range gjson.GetBytes(d.doc, "deviceParents.references.#.managedObject.id").Array() {
			skip[id.String()] = true
		}
	}
	for _, item := range m.pageItems() {
		if item.Level == 0 {
			skip[item.ID] = true
		}
	}
	return m.pickRows("Add child devices to "+page.Title, devicesList, nil, true, "", func(picked []Row) tea.Cmd {
		rows := slices.DeleteFunc(slices.Clone(picked), func(row Row) bool { return skip[row.ID] })
		if len(rows) == 0 {
			return m.notify(noticeInfo, "Not possible: the device itself, its parents and its child devices can't be added")
		}
		c := childCommand(page, page, rows, true)
		if m.session.canDelete() {
			c.Back = []Command{childCommand(page, page, rows, false)}
		}
		return m.run(devicesList, c)
	})
}

// openChild shows the page of a child device. Escape comes back to the same line
func (m *model) openChild(item Item) tea.Cmd {
	back := m.open
	m.openRow(devicesList, inventoryRow(devicesList, item.Doc), overviewSection)
	m.open.back = back
	return nil
}

func (m *model) childMenu(selected *Item) []menuItem {
	add := menuItem{key: "+", label: "Add a child device", short: "add", do: m.addChildren}
	if selected == nil {
		return []menuItem{add}
	}
	item, page := *selected, m.open.row
	row := inventoryRow(devicesList, item.Doc)
	return []menuItem{{key: "enter", label: "Open", short: "open", reads: true, do: func() tea.Cmd { return m.openChild(item) }},
		add,
		{key: "-", label: "Remove from the parent", short: "remove", deletes: true, do: func() tea.Cmd {
			if m.anyBusy(devicesList, []Row{row}) {
				return m.notify(noticeInfo, "This is still being changed")
			}
			parent := m.parentOf(slices.IndexFunc(m.pageItems(), func(other Item) bool { return other.ID == item.ID }))
			c := childCommand(page, parent, []Row{row}, false)
			c.Back = []Command{childCommand(page, parent, []Row{row}, true)}
			return m.run(devicesList, c)
		}}}
}

// path is the title of a page: the names of the parents from which it was opened, and its own. The
// first ones are left out if there is not enough room
func (o *openPage) path(width int) string {
	title := o.row.Title
	for p := o.back; p != nil && p.key.list == devicesList; p = p.back {
		longer := p.row.Title + " › " + title
		if ansi.StringWidth(longer) > width {
			return "… › " + title
		}
		title = longer
	}
	return title
}
