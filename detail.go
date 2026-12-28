package main

import (
	"bytes"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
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
	err      error
	loading  bool
	loaded   bool
	old      bool // read it again
}

type section int

const (
	overviewSection section = iota
	alarmsSection
	operationsSection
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
)

func (o *openPage) sections() []section {
	if o.key.list == devicesList {
		return []section{overviewSection, alarmsSection, operationsSection, jsonSection}
	}
	return []section{jsonSection}
}

// openRow shows the page of a row
func (m *model) openRow(l list, row Row, s section) {
	m.open = &openPage{key: detailKey{l, row.ID}, row: row, section: s}
	m.focus = onPage
	m.outdated(l, row.ID)
}

// outdated lets the detail be read again, when it is needed the next time
func (m *model) outdated(l list, id string) {
	if d := m.details[detailKey{l, id}]; d != nil {
		d.old = true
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
		msg.doc, msg.err = backend.Doc(key.list, key.id)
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
		if msg.key.list.remote() {
			row := inventoryRow(msg.key.list, msg.doc)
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
	case "tab", "right", "l":
		m.goTo(sections[(at+1)%len(sections)])
	case "shift+tab", "left", "h":
		m.goTo(sections[(at+len(sections)-1)%len(sections)])
	case "1", "2", "3", "4":
		if i := int(key[0] - '1'); i < len(sections) {
			m.goTo(sections[i])
		}
	case "v":
		m.goTo(jsonSection)
	case "r":
		m.outdated(o.key.list, o.key.id)
	case "e", "E":
		filter := ""
		if v := m.openTree(); v != nil && key == "e" {
			filter = v.state.filter
		}
		return m.startEdit(o.key.list, []Row{o.row}, filter)
	case "s", "o":
		if o.key.list != devicesList {
			return m.notify(noticeInfo, "Operations are only for devices")
		}
		return m.startOperation([]Row{o.row}, key == "s")
	case "enter", "space":
		if items := m.pageItems(); o.cursor < len(items) {
			m.openItem(items[o.cursor])
		}
	default:
		by, ok := map[string]int{"up": -1, "k": -1, "down": 1, "j": 1, "pgup": -m.pageRows(), "pgdown": m.pageRows(),
			"home": -1 << 30, "end": 1 << 30}[key]
		if ok {
			m.scrollPage(by)
		}
	}
	return nil
}

func (m *model) goTo(s section) { m.open.section, m.open.cursor, m.open.scroll = s, 0, 0 }

func (m *model) scrollPage(by int) {
	o := m.open
	if v := m.openTree(); v != nil {
		v.move(by)
		return
	}
	if o.section == alarmsSection || o.section == operationsSection {
		o.cursor = max(0, min(o.cursor+by, len(m.pageItems())-1))
		return
	}
	o.scroll = max(0, min(o.scroll+by, len(m.pageBody())-m.pageRows()))
}
