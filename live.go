package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

// The lists of what happens, and the alarms and events of the page of a device, are read again by
// themselves. Only what is visible is read, with one request at a time.

const (
	newFor    = 6 * time.Second // how long new rows are marked
	slowAgain = 6               // times the refresh time, after a failed read
	pageEvery = 2               // times the refresh time, for the page of a device: 10 s
)

func (l list) live() bool {
	return l == alarmsList || l == eventsList || l == operationsList || l == bulkOperationsList
}

// liveTarget is what is on the screen and can be read again
type liveTarget struct {
	onPage  bool
	list    list
	section section
	id      string // of the device
}

type (
	liveTickMsg struct{ target liveTarget }
	liveMsg     struct {
		page *page
		gen  int
		rows []Row
		more bool
		err  error
	}
	// freshMsg comes when the marks of new rows are old, to draw them again
	freshMsg struct{}
)

func (m *model) liveTarget() (liveTarget, bool) {
	switch {
	case m.focus == onPage:
		s := m.open.section
		if m.open.key.list == devicesList && (s == alarmsSection || s == eventsSection) {
			return liveTarget{onPage: true, section: s, id: m.open.key.id}, true
		}
	case m.focus != onPanel && m.list.live() && !m.page().paused:
		return liveTarget{list: m.list}, true
	}
	return liveTarget{}, false
}

// liveAllowed is false while the user does something, or something is read or changed already
func (m *model) liveAllowed() bool {
	if m.popup != noPopup || m.preparing != "" || m.quitting || (m.selecting != nil && m.selecting.moved) {
		return false
	}
	if m.focus == onPage {
		return true
	}
	p := m.page()
	return m.focus == onList && p.list.live() && !p.paused && p.loaded && !p.loading && !p.searching && p.loadErr == nil &&
		!slices.ContainsFunc(m.jobs, func(j *job) bool { return j.list == p.list && !j.finished() })
}

// liveSchedule waits for the next time, if there is something to read
func (m *model) liveSchedule() tea.Cmd {
	target, ok := m.liveTarget()
	if !ok || m.refreshTime == 0 || m.liveWaiting || m.liveBusy {
		return nil
	}
	wait := m.refreshTime
	switch {
	case target.onPage:
		wait *= pageEvery
	case m.page().liveFailed:
		wait *= slowAgain
	}
	m.liveWaiting = true
	return tea.Tick(wait, func(time.Time) tea.Msg { return liveTickMsg{target} })
}

func (m *model) liveTick(msg liveTickMsg) tea.Cmd {
	m.liveWaiting = false
	if target, ok := m.liveTarget(); !ok || target != msg.target || !m.liveAllowed() {
		return nil
	}
	if msg.target.onPage {
		m.readPageAgain(msg.target.section)
		return nil
	}
	return m.liveRead()
}

// readPageAgain marks the open section as old, so that it is read
func (m *model) readPageAgain(s section) {
	d := m.details[m.open.key]
	switch {
	case d == nil || !d.loaded || d.loading:
	case s == alarmsSection:
		d.old = true
	case d.parts[s] != nil && !d.parts[s].loading:
		d.parts[s].old = true
	}
}

// liveRead reads the first page of the list
func (m *model) liveRead() tea.Cmd {
	if m.liveBusy || !m.liveAllowed() {
		return nil
	}
	m.liveBusy = true
	p := m.page()
	gen, backend, q := p.gen, p.backend, p.query(1, p.list.pageSize())
	return func() tea.Msg {
		rows, more, err := backend.Find(q)
		return liveMsg{p, gen, rows, more, err}
	}
}

func (m *model) liveDone(msg liveMsg) tea.Cmd {
	m.liveBusy = false
	p := msg.page
	// what was asked for before a change, or while a dialog is open now, is not used
	if msg.gen != p.gen || p != m.page() || !m.liveAllowed() {
		return nil
	}
	if msg.err != nil {
		if p.liveFailed {
			return nil
		}
		p.liveFailed = true
		return m.notify(noticeError, fmt.Sprintf("Could not update the %ss: %s. It is tried again later", p.rowNoun(), msg.err))
	}
	p.liveFailed = false
	if m.merge(p, msg.rows, msg.more) && m.refreshTime > 0 {
		return tea.Tick(newFor, func(time.Time) tea.Msg { return freshMsg{} })
	}
	return nil
}

// toggleLive pauses the updates of the list, or goes on
func (m *model) toggleLive() tea.Cmd {
	p := m.page()
	if !p.list.live() {
		return nil
	}
	p.paused = !p.paused
	if p.paused {
		return nil
	}
	p.liveFailed = false
	return m.liveRead()
}

// merge puts the first page into the rows. It returns true if there are new ones. The row at the
// cursor and the selected rows are not removed, and the cursor stays on its row
func (m *model) merge(p *page, rows []Row, more bool) bool {
	old, cursor, offset := p.all, p.cursor, p.offset
	current := ""
	if cursor < len(p.shown) {
		current = p.shown[cursor].ID
	}
	before := map[string]Row{}
	var newest, oldest time.Time
	for _, row := range old {
		before[row.ID] = row
		if oldest.IsZero() || row.Time.Before(oldest) {
			oldest = row.Time
		}
		if row.Time.After(newest) {
			newest = row.Time
		}
	}
	read := map[string]bool{}
	var last time.Time // the oldest row of the answer
	overlap := false
	for _, row := range rows {
		read[row.ID] = true
		if _, ok := before[row.ID]; ok {
			overlap = true
		}
		if last.IsZero() || row.Time.Before(last) {
			last = row.Time
		}
	}
	p.liveGen, p.behind, p.gone = p.gen, false, map[string]bool{}
	if more && !overlap && len(old) > 0 && last.After(newest) {
		p.behind = true // there would be a hole between the new rows and the known ones
		return false
	}

	merged := slices.Clone(rows)
	older := 0
	for i, row := range old {
		switch {
		case read[row.ID]:
		case more && p.list.newest() && !row.Time.After(last):
			merged, older = append(merged, row), older+1 // it is on a later page
		case more && !p.list.newest():
			merged, older = append(merged, row), older+1
		case row.ID == current || p.isMarked(row.ID):
			p.gone[row.ID] = true
			at := min(i, len(merged))
			if p.list.newest() {
				if at = slices.IndexFunc(merged, func(r Row) bool { return r.Time.Before(row.Time) }); at < 0 {
					at = len(merged)
				}
			}
			merged = slices.Insert(merged, at, row)
		}
	}
	switch {
	case !more:
		p.more = false
	case older == 0:
		p.more = true
	}
	// more of them are on the pages after the first one, which was just read
	p.nextPage = max(2, len(merged)/p.list.pageSize()+1)

	added := false
	now := m.now()
	fresh := map[string]time.Time{}
	for id, at := range p.fresh {
		if now.Sub(at) < newFor {
			fresh[id] = at
		}
	}
	for _, row := range rows {
		// rows which move up from a later page are not new
		if _, ok := before[row.ID]; !ok && !row.Time.Before(oldest) {
			fresh[row.ID], added = now, true
		}
	}
	p.fresh = fresh

	p.setRows(merged)
	p.loadedAt = now
	if current == "" {
		return added
	}
	if !slices.ContainsFunc(p.shown, func(row Row) bool { return row.ID == current }) {
		// its new text does not match the search any more, so the old one stays
		if i := slices.IndexFunc(merged, func(row Row) bool { return row.ID == current }); i >= 0 {
			merged[i] = before[current]
			p.setRows(merged)
			p.cursor = max(0, slices.IndexFunc(p.shown, func(row Row) bool { return row.ID == current }))
		}
	}
	// at the top, new rows come in above the cursor. Otherwise the view does not move
	if offset > 0 || p.cursor >= m.listRows() {
		p.offset = max(0, offset+p.cursor-cursor)
	}
	return added
}

// isGone is true for a row which only stays because of the cursor or the selection
func (p *page) isGone(id string) bool { return p.liveGen == p.gen && p.gone[id] }

func (m *model) isFresh(p *page, id string) bool {
	at, ok := p.fresh[id]
	return ok && m.now().Sub(at) < newFor
}

// liveLabel is in the frame of a list which updates by itself
func (m *model) liveLabel(p *page) string {
	if !p.list.live() {
		return ""
	}
	t := m.theme
	var parts []string
	if p.liveGen == p.gen && p.behind {
		parts = append(parts, fg(t.accent).Render("many new rows, r reloads"))
	} else if p.cursor < len(p.shown) && p.isGone(p.shown[p.cursor].ID) {
		parts = append(parts, fg(t.subtle).Render("row at the cursor left the list"))
	} else if above := m.freshAbove(p); above > 0 {
		parts = append(parts, fg(t.info).Render(fmt.Sprintf("%d new above", above)))
	}
	if p.paused {
		parts = append(parts, fg(t.subtle).Render("paused, R continues"))
	} else {
		parts = append(parts, fg(t.good).Render(symOn)+" "+fg(t.subtle).Render("live"))
	}
	return strings.Join(parts, "  ") + "  "
}

func (m *model) freshAbove(p *page) int {
	n := 0
	for _, row := range p.shown[:min(p.offset, len(p.shown))] {
		if m.isFresh(p, row.ID) {
			n++
		}
	}
	return n
}
