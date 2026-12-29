package main

import (
	"bytes"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/tidwall/gjson"
)

// detailKey is a row of a list
type detailKey struct {
	list list
	id   string
}

// detail is what is only read for one row: the whole JSON, and for a device what happens on it
type detail struct {
	doc      []byte
	root     *node // the same for the screen
	activity Activity
	software []Item
	err      error
	loading  bool
	loaded   bool
	old      bool // read it again
	// parts are only read when their section is shown
	parts map[section]*sectionPart
}

// sectionPart has the lines of one section
type sectionPart struct {
	items           []Item
	err             error
	loading, loaded bool
}

type section int

const (
	overviewSection section = iota
	alarmsSection
	operationsSection
	eventsSection
	measurementsSection
	softwareSection
	servicesSection
	jsonSection
)

// openPage is the page of one row, over the whole screen
type openPage struct {
	key     detailKey
	row     Row
	section section
	cursor  int // in alarms and operations
	scroll  int
	json    tree
}

type (
	detailMsg struct {
		key      detailKey
		doc      []byte
		activity Activity
		err      error
	}
	// restMsg comes when the cursor was on a row for a moment
	restMsg    struct{ key detailKey }
	refreshMsg struct{ key detailKey }
	partMsg    struct {
		key     detailKey
		section section
		items   []Item
		err     error
	}
)

func (o *openPage) sections() []section {
	if o.key.list == devicesList {
		return []section{overviewSection, alarmsSection, operationsSection, eventsSection, measurementsSection, softwareSection, servicesSection, jsonSection}
	}
	if o.key.list.grid() {
		return []section{overviewSection, jsonSection}
	}
	return []section{jsonSection}
}

// openRow shows the page of a row
func (m *model) openRow(l list, row Row, s section) {
	m.open = &openPage{key: detailKey{l, row.ID}, row: row, section: s}
	m.focus = onPage
	m.outdated(l, row.ID)
}

// sectionLists are the lists which show the same as a section, for changes of several rows
var sectionLists = map[section]list{alarmsSection: alarmsList, operationsSection: operationsList, eventsSection: eventsList, servicesSection: servicesList}

// readPart reads the open section, if it is not a part of the detail
func (m *model) readPart() tea.Cmd {
	if m.focus != onPage || m.open.key.list != devicesList {
		return nil
	}
	key, s := m.open.key, m.open.section
	d := m.details[key]
	if d == nil || (s != eventsSection && s != measurementsSection && s != servicesSection) || (d.parts[s] != nil && (d.parts[s].loading || d.parts[s].loaded)) {
		return nil
	}
	if d.parts == nil {
		d.parts = map[section]*sectionPart{}
	}
	if d.parts[s] == nil {
		d.parts[s] = &sectionPart{}
	}
	d.parts[s].loading = true
	backend := m.backend
	return func() tea.Msg {
		msg := partMsg{key: key, section: s}
		if s == measurementsSection {
			docs, err := backend.Measurements(key.id)
			msg.items, msg.err = seriesItems(docs), err
			return msg
		}
		l := sectionLists[s]
		rows, _, err := backend.Find(Query{List: l, In: key.id, Page: 1, Size: activitySize, Filter: l.spec().usualFilter()})
		msg.err = err
		for _, row := range rows {
			msg.items = append(msg.items, Item{ID: row.ID, Title: row.Title, Status: strings.ToUpper(row.State), Time: row.Time, Doc: row.Doc})
		}
		return msg
	}
}

func (m *model) partRead(msg partMsg) {
	if d := m.details[msg.key]; d != nil && d.parts != nil {
		d.parts[msg.section] = &sectionPart{items: msg.items, err: msg.err, loaded: true}
	}
}

// outdated lets the detail be read again, when it is needed the next time
func (m *model) outdated(l list, id string) {
	if d := m.details[detailKey{l, id}]; d != nil {
		d.old = true
		for _, p := range d.parts {
			p.loaded = false
		}
	}
}

// neededDetail is what the screen shows now. It is urgent if the user opened it
func (m *model) neededDetail() (key detailKey, urgent bool) {
	if m.focus == onPage {
		return m.open.key, true
	}
	if rows := m.panelRows(); m.list == devicesList && m.split() && len(rows) == 1 {
		return detailKey{devicesList, rows[0].ID}, false
	}
	return detailKey{}, false
}

// readDetail reads what the screen needs. While the cursor moves through the list nothing is read
func (m *model) readDetail() tea.Cmd {
	key, urgent := m.neededDetail()
	if key.id == "" {
		return nil
	}
	if d := m.details[key]; d != nil && (d.loading || (d.loaded && !d.old)) {
		return nil
	}
	if !urgent && m.restTime > 0 {
		if m.resting {
			return nil
		}
		m.resting = true
		return tea.Tick(m.restTime, func(time.Time) tea.Msg { return restMsg{key} })
	}
	return m.loadDetail(key)
}

func (m *model) rested(msg restMsg) tea.Cmd {
	m.resting = false
	if key, _ := m.neededDetail(); key == msg.key {
		return m.loadDetail(key)
	}
	return nil
}

func (m *model) loadDetail(key detailKey) tea.Cmd {
	d := m.details[key]
	if d == nil {
		d = &detail{}
		m.details[key] = d
	}
	if d.loading {
		return nil
	}
	d.loading, d.old = true, false
	backend := m.backend
	var known []byte // some lists have everything, and no request for one row
	if key.list.grid() && docPath(key.list, "t", key.id) == "" && m.open != nil {
		known = m.open.row.Doc
	}
	return func() tea.Msg {
		msg := detailMsg{key: key}
		var activityErr error
		done := make(chan struct{})
		go func() {
			defer close(done)
			if key.list == devicesList {
				msg.activity, activityErr = backend.Activity(key.id)
			}
		}()
		if known != nil {
			msg.doc = known
		} else {
			msg.doc, msg.err = backend.Doc(key.list, key.id)
		}
		<-done
		if msg.err == nil {
			msg.err = activityErr
		}
		return msg
	}
}

func (m *model) detailRead(msg detailMsg) tea.Cmd {
	d := m.details[msg.key]
	if d == nil {
		return nil
	}
	d.loading, d.loaded, d.err = false, true, msg.err
	if msg.doc != nil {
		if d.root == nil || !bytes.Equal(d.doc, msg.doc) {
			d.root = newTree(linksLast(msg.doc))
		}
		d.doc = msg.doc
		d.software = softwareItems(msg.doc)
		if msg.key.list.remote() {
			row := makeRow(msg.key.list, msg.doc)
			m.pages[msg.key.list].replace(row)
			if m.open != nil && m.open.key == msg.key {
				m.open.row = row
			}
		}
	}
	d.activity = msg.activity
	// follow operations while the page is open
	running := slices.ContainsFunc(d.activity.Operations, func(i Item) bool { return i.Status == "PENDING" || i.Status == "EXECUTING" })
	if m.focus == onPage && m.open.key == msg.key && running && m.refreshTime > 0 {
		return tea.Tick(m.refreshTime, func(time.Time) tea.Msg { return refreshMsg{msg.key} })
	}
	return nil
}

func softwareItems(doc []byte) []Item {
	var items []Item
	for _, item := range gjson.GetBytes(doc, "c8y_SoftwareList").Array() {
		items = append(items, Item{ID: text(item, "name"), Title: text(item, "name"), Value: text(item, "version"), Kind: text(item, "softwareType"), Doc: []byte(item.Raw)})
	}
	slices.SortStableFunc(items, func(a, b Item) int { return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)) })
	return items
}

// linksLast moves the links to parents and children to the end, as they are long and rarely needed
func linksLast(doc []byte) []byte {
	all, err := fields(doc)
	if err != nil {
		return doc
	}
	var links []field
	all = slices.DeleteFunc(all, func(f field) bool {
		if isLink(f.name) {
			links = append(links, f)
		}
		return isLink(f.name)
	})
	return object(append(all, links...))
}

func isLink(name string) bool {
	return slices.Contains([]string{"self", "childDevices", "childAssets", "childAdditions", "deviceParents", "assetParents", "additionParents"}, name)
}

// pageItems are the lines with a cursor
func (m *model) pageItems() []Item {
	return m.details[m.open.key].items(m.open.section)
}

func (m *model) pageKey(key, text string) tea.Cmd {
	m.notice = ""
	o := m.open
	if v := m.openTree(); v != nil {
		if cmd, ok := m.treeKey(v, key, text); ok {
			return cmd
		}
	}
	sections := o.sections()
	at := slices.Index(sections, o.section)
	switch key {
	case "esc", "backspace":
		m.focus, m.open = onList, nil
	case "q":
		return m.quit()
	case "?":
		m.popup, m.scroll = helpPopup, 0
	case "c":
		m.popup, m.scroll = changesPopup, 0
	case "u":
		return m.undo()
	case "tab", "right":
		m.goTo(sections[(at+1)%len(sections)])
	case "shift+tab", "left":
		m.goTo(sections[(at+len(sections)-1)%len(sections)])
	case "1", "2", "3", "4", "5", "6", "7", "8":
		if i := int(key[0] - '1'); i < len(sections) {
			m.goTo(sections[i])
		}
	case "v":
		m.goTo(jsonSection)
	case "r":
		m.outdated(o.key.list, o.key.id)
	case "e", "E":
		if o.key.list.spec().edits == "" {
			cmd, _ := m.startKey(o.key.list, key, []Row{o.row})
			return cmd
		}
		filter := ""
		if v := m.openTree(); v != nil && key == "e" {
			filter = v.state.filter
		}
		return m.startEdit(o.key.list, []Row{o.row}, filter)
	case ":":
		m.listMenu()
	case "x":
		return m.actionMenu(m.pageTarget())
	case "L":
		if l, ok := sectionLists[o.section]; ok {
			return m.drill(l, &Group{ID: o.key.id, Name: o.row.Title})
		}
		return m.notify(noticeInfo, "There is no list for this section")
	case "enter", "space":
		if items := m.pageItems(); o.cursor < len(items) {
			m.openItem(items[o.cursor])
		}
	default:
		if o.section == servicesSection && key == serviceAction.key && len(m.pageItems()) == 0 {
			return m.notify(noticeInfo, "There is no service") // and never a shell command
		}
		// first the keys of the alarm or operation at the cursor, then the ones of the device
		if l, rows := m.pageTarget(); l != o.key.list && key != "g" {
			// never delete the device if the key was for the line
			if cmd, ok := m.startKey(l, key, rows); ok || key == "D" {
				return cmd
			}
		}
		if cmd, ok := m.startKey(o.key.list, key, []Row{o.row}); ok {
			return cmd
		}
		by, ok := map[string]int{"up": -1, "k": -1, "down": 1, "j": 1, "pgup": -m.pageRows(), "pgdown": m.pageRows(),
			"home": -1 << 30, "end": 1 << 30}[key]
		if ok {
			m.scrollPage(by)
		}
	}
	return nil
}

// pageTarget is what the actions are for: the item at the cursor, or the row of the page
func (m *model) pageTarget() (list, []Row) {
	o := m.open
	if l, ok := sectionLists[o.section]; ok {
		if items := m.pageItems(); o.cursor < len(items) {
			return l, []Row{makeRow(l, items[o.cursor].Doc)}
		}
	}
	return o.key.list, []Row{o.row}
}

func (m *model) goTo(s section) {
	m.open.section, m.open.cursor, m.open.scroll = s, 0, 0
	m.open.json.typing = false
}

func (m *model) scrollPage(by int) {
	o := m.open
	if v := m.openTree(); v != nil {
		v.move(by)
		return
	}
	if o.section != overviewSection {
		o.cursor = max(0, min(o.cursor+by, len(m.pageItems())-1))
		return
	}
	o.scroll = max(0, min(o.scroll+by, len(m.pageBody())-m.pageRows()))
}
