package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/tidwall/gjson"
)

// followTime is how long the result of an operation is awaited. A device can be offline for days
const followTime = 10 * time.Minute

// opTarget gets an operation: devices, or one group for a bulk operation
type opTarget struct {
	rows  []Row
	group bool
}

func (o opTarget) list() list {
	if o.group {
		return deviceGroupsList
	}
	return devicesList
}

// note says how many devices do not list the operation
func (o opTarget) note(fragment string) string {
	if n := len(notSupported(o.rows, fragment)); n > 0 && !o.group {
		if len(o.rows) == 1 {
			return "not supported"
		}
		return fmt.Sprintf("not supported by %d of %d", n, len(o.rows))
	}
	return ""
}

func (m *model) operationMenu() []menuItem {
	device := func(l list, label string) formField {
		return formField{name: label, label: strings.ToUpper(label[:1]) + label[1:], kind: rowsField, from: l, needed: true}
	}
	versionOf := func(name string) func(f *form) (*Group, error) {
		return func(f *form) (*Group, error) {
			row := f.row(name)
			if row.ID == "" {
				return nil, errors.New("first choose the " + name)
			}
			group := byID(row)
			return &group, nil
		}
	}
	target := m.opTarget
	item := func(label, fragment string, do func() tea.Cmd) menuItem {
		return menuItem{label: label, note: target.note(fragment), do: do}
	}
	items := []menuItem{
		item("Shell command", "c8y_Command", func() tea.Cmd { m.openShell(); return nil }),
		item("Restart", "c8y_Restart", func() tea.Cmd {
			return m.sendTo("Restart", []field{{"description", marshal("Restart device")}, {"c8y_Restart", json.RawMessage("{}")}})
		}),
		item("Install software", "c8y_SoftwareUpdate", func() tea.Cmd {
			version := device(softwareVersionsList, "version")
			version.query = versionOf("software")
			m.ask(form{title: "Install software on " + m.targetName(target), fields: []formField{device(softwareList, "software"), version}, done: func(f *form) tea.Cmd {
				software, version := f.row("software"), f.row("version")
				entry := map[string]string{"name": software.Title, "version": version.Title, "url": gjson.GetBytes(version.Doc, "c8y_Software.url").String(), "action": "install"}
				if kind := gjson.GetBytes(software.Doc, "softwareType").String(); kind != "" {
					entry["softwareType"] = kind
				}
				label := "Install " + software.Title + " " + version.Title
				return m.sendTo(label, []field{{"description", marshal(label)}, {"c8y_SoftwareUpdate", marshal([]any{entry})}})
			}})
			return nil
		}),
	}
	if !target.group {
		items = append(items, item("Remove software", "c8y_SoftwareUpdate", m.removeSoftware))
	}
	return append(items,
		item("Update the firmware", "c8y_Firmware", func() tea.Cmd {
			version := device(firmwareVersionsList, "version")
			version.query = versionOf("firmware")
			m.ask(form{title: "Update the firmware of " + m.targetName(target), fields: []formField{device(firmwareList, "firmware"), version}, done: func(f *form) tea.Cmd {
				firmware, version := f.row("firmware"), f.row("version")
				label := "Update the firmware to " + firmware.Title + " " + version.Title
				return m.sendTo(label, []field{{"description", marshal(label)}, {"c8y_Firmware", marshal(map[string]string{
					"name": firmware.Title, "version": version.Title, "url": gjson.GetBytes(version.Doc, "c8y_Firmware.url").String()})}})
			}})
			return nil
		}),
		item("Send a configuration", sendConfig, func() tea.Cmd {
			return m.sendConfiguration("")
		}),
		item("Get a configuration", getConfig, func() tea.Cmd {
			var types []string
			for _, row := range target.rows {
				for _, name := range configTypes(row.Doc) {
					if !slices.Contains(types, name) {
						types = append(types, name)
					}
				}
			}
			m.ask(form{title: "Get a configuration from " + m.targetName(target), fields: []formField{{name: "type", label: "Type", needed: true, hint: "e.g. tedge.toml", known: types}},
				done: func(f *form) tea.Cmd { return m.getConfiguration(f.value("type")) }})
			return nil
		}),
		item("Apply a device profile", "c8y_DeviceProfile", func() tea.Cmd {
			return m.pickRows("Choose the device profile", profilesList, nil, false, "", func(rows []Row) tea.Cmd { return m.applyProfile(rows[0]) })
		}),
		item("Your own JSON", "", func() tea.Cmd {
			text := []byte("{\n  \"description\": \"\",\n  \"c8y_Example\": {}\n}\n")
			return m.openEditor(draft{list: devicesList, operation: true, target: target, before: text, text: text})
		}))
}

// applyProfile sends a device profile to the targets
func (m *model) applyProfile(row Row) tea.Cmd {
	profile := gjson.GetBytes(row.Doc, "c8y_DeviceProfile")
	if !profile.Exists() {
		return m.notify(noticeError, row.Title+" is empty")
	}
	label := "Apply the profile " + row.Title
	return m.sendTo(label, []field{{"description", marshal(label)}, {"profileId", marshal(row.ID)}, {"profileName", marshal(row.Title)},
		{"c8y_DeviceProfile", json.RawMessage(profile.Raw)}})
}

// removeSoftware shows what is installed on the devices. A device only gets what it has
func (m *model) removeSoftware() tea.Cmd {
	target := m.opTarget
	installed := func(device Row) []gjson.Result { return gjson.GetBytes(device.Doc, "c8y_SoftwareList").Array() }
	key := func(item gjson.Result) string {
		return item.Get("name").String() + "\n" + item.Get("version").String() + "\n" + item.Get("softwareType").String()
	}
	var rows []Row
	at := map[string]int{}
	for _, device := range target.rows {
		for _, item := range installed(device) {
			i, ok := at[key(item)]
			if !ok {
				i = len(rows)
				at[key(item)] = i
				rows = append(rows, Row{ID: key(item), Title: text(item, "name"), Name: strings.TrimSpace(text(item, "version") + "  " + text(item, "softwareType")), Doc: []byte("0")})
			}
			n, _ := strconv.Atoi(string(rows[i].Doc))
			rows[i].Doc = []byte(strconv.Itoa(n + 1))
		}
	}
	if len(rows) == 0 {
		return m.notify(noticeInfo, "No software is in the JSON of "+m.targetName(target))
	}
	if len(target.rows) > 1 {
		for i := range rows {
			rows[i].Name += fmt.Sprintf("  on %s", rows[i].Doc)
		}
	}
	slices.SortStableFunc(rows, func(a, b Row) int { return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)) })
	return m.pickOf("Remove software from "+m.targetName(target), softwareList, rows, true, func(picked []Row) tea.Cmd {
		var commands []Command
		label := "Remove " + quote(picked, "software package")
		for _, device := range target.rows {
			var entries []any
			for _, item := range installed(device) {
				if slices.ContainsFunc(picked, func(r Row) bool { return r.ID == key(item) }) {
					entry := map[string]string{"name": item.Get("name").String(), "version": item.Get("version").String(), "action": "delete"}
					if kind := item.Get("softwareType").String(); kind != "" {
						entry["softwareType"] = kind
					}
					entries = append(entries, entry)
				}
			}
			if len(entries) == 0 {
				continue
			}
			body := []field{{"description", marshal(label)}, {"c8y_SoftwareUpdate", marshal(entries)}}
			i := slices.IndexFunc(commands, func(c Command) bool { return string(object(c.Body)) == string(object(body)) })
			if i < 0 {
				i = len(commands)
				commands = append(commands, Command{Kind: sendOperation, List: devicesList, Label: label, Body: body})
			}
			commands[i].Rows = append(commands[i].Rows, device)
		}
		m.confirm(&job{list: devicesList, commands: commands})
		return nil
	})
}

// sendTo shows the dialog for an operation. For a group, c8y creates a bulk operation
func (m *model) sendTo(label string, body []field, preview ...string) tea.Cmd {
	if !m.opTarget.group {
		j := m.operationJob(label, body)
		j.commands[0].Preview = preview
		m.confirm(j)
		return nil
	}
	group := m.opTarget.rows[0]
	m.ask(form{title: "Bulk operation for " + group.Title, fields: []formField{
		{name: "start", label: "Start in minutes", value: "1", needed: true, check: isNumber},
		{name: "ramp", label: "Seconds between two devices", value: "1", needed: true, check: isSeconds},
	}, note: label, done: func(f *form) tea.Cmd {
		c := Command{Do: []string{"bulkoperations", "create", "--group", placeholder, "--startDate", f.value("start") + "m", "--creationRampSec", f.value("ramp"),
			"--operation", string(object(body))}, Rows: []Row{group}, Sign: symAdd, Preview: preview,
			Say: fmt.Sprintf("Send %q to all devices of %%s", clean(label)), Past: fmt.Sprintf("Created the bulk operation %q for %%s", clean(label))}
		return m.run(deviceGroupsList, c)
	}})
	return nil
}

// sendNow sends an operation without a question
func (m *model) sendNow(label string, body []field) tea.Cmd {
	m.popup, m.notice = noPopup, ""
	return m.apply(m.operationJob(label, body))
}

// sent is an operation which was created for a device
type sent struct {
	row  Row
	item Item
}

func (s sent) finished() bool { return s.item.Status == "SUCCESSFUL" || s.item.Status == "FAILED" }

type (
	pollMsg   struct{ job *job }
	statusMsg struct {
		job   *job
		items []Item
		err   error
	}
)

// startOperation opens the menu, or directly the shell command
func (m *model) startOperation(target opTarget, shell bool) tea.Cmd {
	m.opTarget = target
	if shell {
		m.openShell()
	} else {
		m.openMenu("Send to "+m.targetName(target), m.operationMenu())
	}
	return nil
}

func (m *model) openShell() {
	m.popup, m.shell, m.shellAt = shellPopup, "", len(m.shellHistory)
}

// notSupported returns the devices which don't list the operation as supported. This is only a
// warning, as the list of a device can be incomplete
func notSupported(rows []Row, fragment string) []Row {
	return slices.DeleteFunc(slices.Clone(rows), func(row Row) bool {
		return fragment == "" || slices.ContainsFunc(gjson.GetBytes(row.Doc, "c8y_SupportedOperations").Array(),
			func(name gjson.Result) bool { return name.String() == fragment })
	})
}

func (m *model) operationJob(label string, body []field) *job {
	return &job{list: devicesList, commands: []Command{{
		Kind: sendOperation, List: devicesList, Label: label, Rows: m.opTarget.rows, Body: body,
	}}}
}

func (m *model) editedOperation(d draft) tea.Cmd {
	body, err := fields(d.text)
	if err == nil && string(d.text) == string(d.before) {
		return m.notify(noticeInfo, "Nothing was sent")
	}
	if err == nil {
		if _, ok := find(body, "deviceId"); ok {
			err = errors.New(`leave out "deviceId", it is added for each device`)
		} else if operationFragment(d.text) == "" {
			err = errors.New(`a fragment is missing, e.g. "c8y_Restart": {}`)
		}
	}
	if err != nil {
		return m.keepDraft(d, err)
	}
	m.opTarget = d.target
	return m.sendTo(operationTitle(d.text), body, diff("", string(pretty(object(body))))...)
}

func (m *model) shellKey(key, text string) tea.Cmd {
	switch key {
	case "esc":
		m.popup = noPopup
	case "up", "down":
		by := 1
		if key == "up" {
			by = -1
		}
		m.shellAt = max(0, min(m.shellAt+by, len(m.shellHistory)))
		m.shell = ""
		if m.shellAt < len(m.shellHistory) {
			m.shell = m.shellHistory[m.shellAt]
		}
	case "enter":
		command := strings.TrimSpace(m.shell)
		if command == "" {
			return nil
		}
		if n := len(m.shellHistory); n == 0 || m.shellHistory[n-1] != command {
			m.shellHistory = append(m.shellHistory, command)
		}
		m.popup = noPopup
		send := m.sendNow
		if m.opTarget.group || len(m.opTarget.rows) > 1 {
			send = func(label string, body []field) tea.Cmd { return m.sendTo(label, body) }
		}
		return send("$ "+command, []field{
			{"description", marshal("Shell command: " + command)},
			{"c8y_Command", marshal(map[string]string{"text": command})},
		})
	default:
		if value, ok := editText(m.shell, key, text); ok {
			m.shell = value
		}
	}
	return nil
}

// operationsSent reads the output of c8y: one operation on each line. A device without one got
// no operation
func (m *model) operationsSent(j *job) tea.Cmd {
	missing := 0
	var err error
	for i, cmd := range j.commands {
		created := map[string]Item{}
		if i < len(j.errs) {
			err = cmp.Or(err, j.errs[i])
			for line := range strings.Lines(j.outputs[i]) {
				doc := []byte(strings.TrimSpace(line))
				if device := gjson.GetBytes(doc, "deviceId").String(); device != "" {
					item := Item{ID: gjson.GetBytes(doc, "id").String(), Title: operationTitle(doc), Status: gjson.GetBytes(doc, "status").String(),
						Time: when(gjson.ParseBytes(doc), "creationTime"), Doc: doc}
					if item.Time.IsZero() {
						item.Time = m.now()
					}
					created[device] = item
				}
			}
		}
		open := cmd
		open.Rows = nil
		for _, row := range cmd.Rows {
			if item, ok := created[row.ID]; ok {
				j.sent = append(j.sent, sent{row, item})
			} else {
				open.Rows = append(open.Rows, row)
			}
		}
		if len(open.Rows) > 0 {
			j.open = append(j.open, open)
			missing += len(open.Rows)
		}
	}
	j.state = jobDone
	if m.session.Dry {
		j.open = nil
		return tea.Batch(m.notify(noticeGood, "Dry run, nothing was sent: "+j.sentence()), m.nextJob())
	}
	var note tea.Cmd
	if missing > 0 || err != nil {
		j.state = jobFailed
		if missing > 0 && err != nil {
			j.problems = append(j.problems, "Look at the operations of these "+j.list.noun()+"s before you try again, as one could have been created")
		}
		note = m.notify(noticeError, fmt.Sprintf("Not sent to %s. Press c for details", plural(missing, j.list.noun())))
	}
	m.othersOld(j.list)
	for _, s := range j.sent {
		m.outdated(j.list, s.row.ID)
	}
	j.followUntil = m.now().Add(followTime)
	// the page of a device shows the operations anyway, but not the whole output of a command
	shell := strings.HasPrefix(j.commands[0].Label, "$ ")
	if len(j.sent) > 0 && m.popup == noPopup && (shell || !m.showsOperations()) {
		m.popup, m.result, m.scroll = resultPopup, j, 0
	}
	return tea.Batch(note, m.nextJob(), m.poll(j))
}

// poll asks for the status after a while. The time grows, as most answers are quick, and some
// devices are offline
func (m *model) poll(j *job) tea.Cmd {
	if j.unfinished() == 0 || m.now().After(j.followUntil) {
		return nil
	}
	wait := min(m.pollTime*time.Duration(1+j.polls/5), 10*m.pollTime)
	return tea.Tick(wait, func(time.Time) tea.Msg { return pollMsg{j} })
}

// unfinished is the number of operations without a result
func (j *job) unfinished() int {
	n := 0
	for _, s := range j.sent {
		if !s.finished() {
			n++
		}
	}
	return n
}

func (m *model) readStatus(j *job) tea.Cmd {
	var ids []string
	for _, s := range j.sent {
		if !s.finished() {
			ids = append(ids, s.item.ID)
		}
	}
	j.polls++
	backend := m.backend
	return func() tea.Msg { items, err := backend.Operations(ids); return statusMsg{j, items, err} }
}

func (m *model) statusRead(msg statusMsg) tea.Cmd {
	j := msg.job
	j.pollErr = msg.err // shown, and tried again
	for _, item := range msg.items {
		for i := range j.sent {
			if item.ID != "" && j.sent[i].item.ID == item.ID {
				if j.sent[i].item.Status != item.Status {
					m.outdated(j.list, j.sent[i].row.ID)
				}
				if item.Time.IsZero() {
					item.Time = j.sent[i].item.Time
				}
				item.Title = cmp.Or(item.Title, operationTitle(item.Doc))
				j.sent[i].item = item
			}
		}
	}
	if j.unfinished() > 0 {
		return m.poll(j)
	}
	var after tea.Cmd
	if j.list == servicesList {
		after = m.servicesOld()
	}
	if m.popup == resultPopup && m.result == j {
		return after // it is on the screen
	}
	failed := 0
	for _, s := range j.sent {
		if s.item.Status == "FAILED" {
			failed++
		}
	}
	label := j.commands[0].Label
	if failed > 0 {
		return tea.Batch(after, m.notify(noticeError, fmt.Sprintf("%s: failed on %d of %s. Press c for details", label, failed, plural(len(j.sent), j.list.noun()))))
	}
	return tea.Batch(after, m.notify(noticeGood, fmt.Sprintf("%s: successful on %s   c shows the details", label, plural(len(j.sent), j.list.noun()))))
}

func (m *model) resultKey(key string) tea.Cmd {
	switch key {
	case "s":
		if m.result.list == servicesList {
			return nil
		}
		rows := make([]Row, 0, len(m.result.sent))
		for _, s := range m.result.sent {
			rows = append(rows, s.row)
		}
		m.popup = noPopup
		return m.startOperation(opTarget{rows: rows}, true)
	case "c":
		m.showCommands, m.scroll = !m.showCommands, 0
	case "y":
		text := outputOf(m.result)
		if text == "" {
			return m.notify(noticeInfo, "There is no output yet")
		}
		return m.copied(text, "the output")
	case "esc", "enter", "q":
		m.popup = noPopup
	default:
		m.scrollKey(key)
	}
	return nil
}
