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
	old             bool // read it again
}

type section int

const (
	overviewSection section = iota
	alarmsSection
	operationsSection
	eventsSection
	measurementsSection
	softwareSection
	configurationSection
	servicesSection
	logsSection
	accessSection
	childrenSection
	identitySection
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
	// the filter of the software
	search, kind string
	typing       bool
	back         *openPage // the page from which this one was opened, e.g. of the parent device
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
	refreshMsg struct {
		key detailKey
		id  int
	}
	partMsg struct {
		key     detailKey
		section section
		items   []Item
		err     error
	}
)

func (o *openPage) sections() []section {
	if o.key.list == devicesList {
		return []section{overviewSection, alarmsSection, operationsSection, eventsSection, measurementsSection, softwareSection, configurationSection, servicesSection,
			logsSection, accessSection, childrenSection, identitySection, jsonSection}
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
	spec := s.spec()
	if d == nil || (spec.read == nil && !slices.Contains([]section{eventsSection, measurementsSection, servicesSection}, s)) {
		return nil
	}
	if p := d.parts[s]; p != nil && (p.loading || (p.loaded && !p.old)) {
		return nil
	}
	if spec.read != nil && (!d.loaded || d.loading) {
		return nil // the JSON of the device can say what it has
	}
	if d.parts == nil {
		d.parts = map[section]*sectionPart{}
	}
	if d.parts[s] == nil {
		d.parts[s] = &sectionPart{}
	}
	d.parts[s].loading, d.parts[s].old = true, false
	backend, doc := m.backend, d.doc
	return func() tea.Msg {
		msg := partMsg{key: key, section: s}
		if s == measurementsSection {
			docs, err := backend.Measurements(key.id)
			msg.items, msg.err = seriesItems(docs), err
			return msg
		}
		if spec.read != nil {
			msg.items, msg.err = spec.read(backend, key.id, doc)
			return msg
		}
		l := sectionLists[s]
		rows, _, err := backend.Find(Query{List: l, In: key.id, Page: 1, Size: activitySize, Filter: l.spec().usualFilter()})
		msg.err = err
		for _, row := range rows {
			item := Item{ID: row.ID, Title: row.Title, Status: strings.ToUpper(row.State), Time: row.Time, Doc: row.Doc}
			if s == eventsSection {
				doc := gjson.ParseBytes(row.Doc)
				item.Kind, item.Value = text(doc, "type"), eventData(doc)
			}
			msg.items = append(msg.items, item)
		}
		return msg
	}
}

func (m *model) partRead(msg partMsg) {
	if d := m.details[msg.key]; d != nil && d.parts != nil {
		old := d.parts[msg.section] != nil && d.parts[msg.section].old // changed while it was read
		m.keepItem(func() {
			d.parts[msg.section] = &sectionPart{items: msg.items, err: msg.err, loaded: true, old: old}
		})
	}
}

// keepItem leaves the cursor on the same item while the items change, so that a key is not for
// another one
func (m *model) keepItem(change func()) {
	id := ""
	if m.focus == onPage {
		if items := m.pageItems(); m.open.cursor < len(items) {
			id = items[m.open.cursor].ID
		}
	}
	change()
	if id == "" {
		return
	}
	if i := slices.IndexFunc(m.pageItems(), func(item Item) bool { return item.ID == id }); i >= 0 {
		m.open.cursor = i
	}
}

// outdated lets the detail be read again, when it is needed the next time
func (m *model) outdated(l list, id string) {
	if d := m.details[detailKey{l, id}]; d != nil {
		d.old = true
		for _, p := range d.parts {
			p.old = true
		}
	}
}

// readAgain keeps an open page up to date
func (m *model) readAgain(msg refreshMsg) {
	if msg.id != m.refresh || m.focus != onPage || m.open.key != msg.key {
		return
	}
	// some parts only change after an operation or command. Such a change can be known already, but
	// not read yet
	keep := map[*sectionPart]bool{}
	for s, p := range m.details[msg.key].parts {
		if s.spec().slow {
			keep[p] = p.old
		}
	}
	m.outdated(msg.key.list, msg.key.id)
	for p, old := range keep {
		p.old = old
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
	m.keepItem(func() { m.setDetail(d, msg) })
	if m.focus != onPage || m.open.key != msg.key || msg.key.list != devicesList || m.refreshTime == 0 {
		return nil
	}
	// follow new operations. A device which is offline can have old ones for days
	wait := 6 * m.refreshTime
	if slices.ContainsFunc(d.activity.Operations, func(i Item) bool { return !(sent{item: i}).finished() && m.now().Sub(i.Time) < followTime }) {
		wait = m.refreshTime
	}
	m.refresh++
	id := m.refresh
	return tea.Tick(wait, func(time.Time) tea.Msg { return refreshMsg{msg.key, id} })
}

func (m *model) setDetail(d *detail, msg detailMsg) {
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

func (m *model) pageKey(key, text string) tea.Cmd {
	m.notice = ""
	o := m.open
	if v := m.openTree(); v != nil {
		if cmd, ok := m.treeKey(v, key, text); ok {
			return cmd
		}
	}
	o.cursor = max(0, min(o.cursor, len(m.pageItems())-1)) // there can be fewer now
	if o.section == softwareSection {
		if cmd, ok := m.softwareKey(key, text); ok {
			return cmd
		}
	}
	if cmd, ok := m.sectionKey(key); ok {
		return cmd
	}
	sections := o.sections()
	at := slices.Index(sections, o.section)
	switch key {
	case "O":
		m.hideOperations = !m.hideOperations
	case "esc", "backspace":
		if o.back != nil {
			m.open = o.back
			m.outdated(m.open.key.list, m.open.key.id) // something can have changed meanwhile
			return nil
		}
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
	case "1", "2", "3", "4", "5", "6", "7", "8", "9", "0":
		if i := (int(key[0]-'0') + 9) % 10; i < len(sections) {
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
		if title, entries := m.sectionMenu(); len(entries) > 0 {
			m.openMenu(title, entries)
			return nil
		}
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
	m.open.json.typing, m.open.typing = false, false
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
