package main

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/tidwall/gjson"
)

const (
	logFragment = "c8y_LogfileRequest"
	logDays     = 30
	logTime     = "2006-01-02T15:04:05-0700"
)

func logsSpec() sectionSpec {
	return sectionSpec{empty: fmt.Sprintf("No log files were requested in the last %d days", logDays),
		read: readLogs, line: (*model).logLine, menu: (*model).logMenu}
}

// supportedLogs are the types of log files which a device lists
func supportedLogs(doc []byte) []string {
	var found []string
	for _, name := range gjson.GetBytes(doc, "c8y_SupportedLogs").Array() {
		if name := clean(name.String()); name != "" && !slices.Contains(found, name) {
			found = append(found, name)
		}
	}
	return found
}

func readLogs(b Backend, device string, doc []byte) ([]Item, error) {
	body, err := b.Read("/devicecontrol/operations", url.Values{"deviceId": {device}, "fragmentType": {logFragment}, "revert": {"true"},
		"pageSize": {"50"}, "dateFrom": {time.Now().AddDate(0, 0, -logDays).UTC().Format(time.RFC3339)}})
	if err != nil {
		return nil, err
	}
	var items []Item
	for _, op := range gjson.GetBytes(body, "operations").Array() {
		// not every server filters by the fragment
		if !op.Get(logFragment).Exists() {
			continue
		}
		items = append(items, Item{ID: op.Get("id").String(), Title: text(op, logFragment+".logFile"), Status: op.Get("status").String(),
			Time: when(op, "creationTime"), Doc: []byte(op.Raw)})
	}
	if len(items) == 0 && len(supportedLogs(doc)) == 0 {
		return nil, emptyNote("No log files were requested, and the device does not list its logs")
	}
	return items, nil
}

// parseLogTime reads the times of a request, which can be written in two ways
func parseLogTime(value string) time.Time {
	for _, layout := range []string{logTime, time.RFC3339} {
		if at, err := time.Parse(layout, value); err == nil {
			return at
		}
	}
	return time.Time{}
}

func period(request gjson.Result) string {
	from, to := parseLogTime(request.Get("dateFrom").String()), parseLogTime(request.Get("dateTo").String())
	if from.IsZero() || to.IsZero() {
		return ""
	}
	from, to = from.Local(), to.Local()
	end := "01-02 15:04"
	if from.YearDay() == to.YearDay() && from.Year() == to.Year() {
		end = "15:04"
	}
	return from.Format("01-02 15:04") + " to " + to.Format(end)
}

func (m *model) logLine(item *Item, cursor bool, width int) string {
	span, search, state, asked := 26, 0, 10, 13
	if width < 64 {
		span = 0
	}
	if width >= 90 {
		search = width / 5
	}
	// the icon has an own cell, and each cell is followed by a space
	name := max(8, width-span-search-state-asked-10)
	cells := []cell{{text: "", wide: name}, {wide: span, style: fg(m.theme.subtle)}, {wide: search, style: fg(m.theme.subtle)},
		{wide: 1}, {wide: state}, {wide: asked, style: fg(m.theme.subtle)}}
	if item == nil {
		for i, title := range []string{"Log", "Period", "Only lines with", " ", "Status", "Requested"} {
			cells[i].text = title
		}
		return m.tableNames(width, cells...)
	}
	request := gjson.GetBytes(item.Doc, logFragment)
	icon, style := m.statusIcon(item.Status)
	if (item.Status == "PENDING" || item.Status == "EXECUTING") && m.now().Sub(item.Time) < followTime {
		icon = spinner[m.spin%len(spinner)]
	}
	cells[0].text, cells[1].text, cells[2].text = item.Title, period(request), text(request, "searchText")
	cells[3], cells[4] = cell{text: icon, wide: 1, style: style}, cell{text: strings.ToLower(clean(item.Status)), wide: state, style: style}
	cells[5].text = m.ago(item.Time)
	return m.tableLine(cursor, width, cells...)
}

// openDevice is the row of the open page, with the whole JSON if it was read
func (m *model) openDevice() Row {
	if d := m.details[m.open.key]; d != nil && d.doc != nil {
		return makeRow(devicesList, d.doc)
	}
	return m.open.row
}

func (m *model) logMenu(selected *Item) []menuItem {
	device := m.openDevice()
	target := opTarget{rows: []Row{device}}
	note := target.note(logFragment)
	kind := ""
	if selected != nil {
		kind = selected.Title
	}
	get := menuItem{key: "g", label: "Get a log file", short: "get", note: note, do: func() tea.Cmd { return m.askLog(device, kind) }}
	if selected == nil {
		return []menuItem{get}
	}
	item := *selected
	return []menuItem{{key: "enter", label: "Show", short: "show", reads: true, do: func() tea.Cmd { return m.showLog(device, item) }},
		get,
		{key: "t", label: "Get it again", short: "again", note: note, do: func() tea.Cmd { return m.logAgain(device, item) }},
		{key: "w", label: "Save to a file", short: "save", reads: true, do: func() tea.Cmd { return m.saveLog(item) }}}
}

// logRequest is what the device gets
type logRequest struct {
	LogFile      string `json:"logFile"`
	DateFrom     string `json:"dateFrom"`
	DateTo       string `json:"dateTo"`
	SearchText   string `json:"searchText"`
	MaximumLines int    `json:"maximumLines"`
}

func isLines(text string) error {
	if n, err := strconv.Atoi(text); err != nil || n < 1 {
		return errors.New("must be a whole number above 0")
	}
	return nil
}

func (m *model) askLog(device Row, kind string) tea.Cmd {
	known := supportedLogs(device.Doc)
	if kind == "" && len(known) > 0 {
		kind = known[0]
	}
	m.ask(form{title: "Get a log file from " + device.Title, fields: []formField{
		{name: "log", label: "Log", value: kind, needed: true, hint: "name of the log", known: known},
		{name: "period", label: "Period", kind: choiceField, value: "24h", options: []option{{"1h", "last hour"}, {"24h", "last 24 hours"}, {"168h", "last 7 days"}}},
		{name: "search", label: "Only lines with", hint: "optional"},
		{name: "lines", label: "Lines at most", value: "1000", needed: true, check: isLines},
	}, done: func(f *form) tea.Cmd {
		length, _ := time.ParseDuration(f.value("period"))
		lines, _ := strconv.Atoi(f.value("lines"))
		return m.requestLog(device, f.value("log"), length, f.value("search"), lines)
	}})
	return nil
}

// requestLog asks the device to upload a log. This changes nothing on it, so it is only confirmed
// if there is something to know before
func (m *model) requestLog(device Row, kind string, length time.Duration, search string, lines int) tea.Cmd {
	now := m.now().Local()
	m.opTarget = opTarget{rows: []Row{device}}
	label := "Get the log file " + clean(kind)
	body := []field{{"description", marshal("Get the log file " + kind)}, {logFragment, marshal(logRequest{kind,
		now.Add(-length).Format(logTime), now.Format(logTime), search, lines})}}
	if len(m.operationWarnings(m.opTarget.rows, logFragment)) > 0 {
		return m.sendTo(label, body)
	}
	return m.sendNow(label, body)
}

// logAgain asks for the same again, with a period of the same length which ends now
func (m *model) logAgain(device Row, item Item) tea.Cmd {
	request := gjson.GetBytes(item.Doc, logFragment)
	length := parseLogTime(request.Get("dateTo").String()).Sub(parseLogTime(request.Get("dateFrom").String()))
	if length <= 0 {
		length = 24 * time.Hour
	}
	return m.requestLog(device, request.Get("logFile").String(), length, request.Get("searchText").String(),
		cmp.Or(int(request.Get("maximumLines").Int()), 1000))
}

// logPath finds the id in the address of a file of Cumulocity
var logPath = regexp.MustCompile(`/(event/events|inventory/binaries)/([0-9A-Za-z][0-9A-Za-z_-]{0,63})(/binaries)?/?$`)

// logSource is where the file of a finished request is. The address which the device sent is never
// requested: only its id is used, with the tenant of the session
func logSource(item Item) (id string, ofEvent bool, problem string) {
	switch item.Status {
	case "SUCCESSFUL":
	case "FAILED":
		reason := text(gjson.ParseBytes(item.Doc), "failureReason")
		return "", false, strings.TrimSuffix("The request for "+item.Title+" failed: "+reason, ": ")
	default:
		return "", false, "The device did not send " + item.Title + " yet. It is " + strings.ToLower(clean(item.Status))
	}
	address := gjson.GetBytes(item.Doc, logFragment+".file").String()
	if address == "" {
		return "", false, "The device did not say where the file of " + item.Title + " is"
	}
	parsed, err := url.Parse(address)
	if err == nil {
		if found := logPath.FindStringSubmatch(parsed.Path); found != nil && (found[1] == "event/events") == (found[3] != "") {
			return found[2], found[1] == "event/events", ""
		}
	}
	return "", false, "The device answered with an address which is not a file of Cumulocity"
}

// logName is the name of a file for a log
func (m *model) logName(item Item) string {
	at := item.Time
	if at.IsZero() {
		at = m.now()
	}
	name := localName(item.Title) + "-" + at.Local().Format("20060102-150405")
	if !strings.Contains(item.Title, ".") {
		name += ".log"
	}
	return name
}

func (m *model) showLog(device Row, item Item) tea.Cmd {
	id, ofEvent, problem := logSource(item)
	if problem != "" {
		return m.notify(noticeInfo, problem)
	}
	backend := m.backend
	f := file{device: device, item: item, name: m.logName(item), of: "of " + device.Title + ", requested " + m.ago(item.Time)}
	return m.showFile(f, 0, func() ([]byte, error) {
		if ofEvent {
			return backend.File(id)
		}
		return backend.Binary(id)
	})
}

func (m *model) saveLog(item Item) tea.Cmd {
	id, ofEvent, problem := logSource(item)
	if problem != "" {
		return m.notify(noticeInfo, problem)
	}
	command := []string{"binaries", "get", "--id", id}
	if ofEvent {
		command = []string{"events", "downloadBinary", "--id", id}
	}
	return m.saveAs("Save "+item.Title, m.logName(item), func(path string) tea.Cmd { return m.download(path, command...) })
}
