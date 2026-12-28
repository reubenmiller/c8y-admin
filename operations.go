package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/tidwall/gjson"
)

// followTime is how long the result of an operation is awaited. A device can be offline for days
const followTime = 10 * time.Minute

// operationKind is one line in the menu of operations
type operationKind struct {
	name, fragment string
	body           []field // nil if the user writes it
}

var operationKinds = []operationKind{
	{name: "Shell command", fragment: "c8y_Command"},
	{name: "Restart", fragment: "c8y_Restart", body: []field{
		{"description", json.RawMessage(`"Restart device"`)}, {"c8y_Restart", json.RawMessage("{}")}}},
	{name: "Your own JSON", fragment: ""},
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
func (m *model) startOperation(rows []Row, shell bool) tea.Cmd {
	switch {
	case !m.session.canUpdate():
		return m.readOnly()
	case len(rows) == 0:
		return nil
	case m.anyBusy(devicesList, rows):
		return m.notify(noticeInfo, "These are still being changed")
	}
	m.opTargets, m.opCursor, m.scroll = rows, 0, 0
	m.popup = operationPopup
	if shell {
		m.openShell()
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

func (m *model) operationKey(key string) tea.Cmd {
	switch key {
	case "up", "k":
		m.opCursor = max(0, m.opCursor-1)
	case "down", "j":
		m.opCursor = min(len(operationKinds)-1, m.opCursor+1)
	case "esc", "q":
		m.popup = noPopup
	case "enter", "space":
		kind := operationKinds[m.opCursor]
		switch {
		case kind.fragment == "c8y_Command":
			m.openShell()
		case kind.body == nil:
			m.popup = noPopup
			text := []byte("{\n  \"description\": \"\",\n  \"c8y_Example\": {}\n}\n")
			return m.openEditor(draft{list: devicesList, operation: true, targets: m.opTargets, before: text, text: text})
		default:
			m.popup = noPopup
			m.confirm(m.operationJob(kind.name, kind.body))
		}
	}
	return nil
}

func (m *model) operationJob(label string, body []field) *job {
	return &job{list: devicesList, commands: []Command{{
		Kind: sendOperation, List: devicesList, Label: label, Rows: m.opTargets, Body: body,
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
	m.opTargets = d.targets
	j := m.operationJob(operationTitle(d.text), body)
	j.commands[0].Preview = diff("", string(pretty(object(body))))
	m.confirm(j)
	return nil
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
		j := m.operationJob("$ "+command, []field{
			{"description", marshal("Shell command: " + command)},
			{"c8y_Command", marshal(map[string]string{"text": command})},
		})
		m.popup = noPopup
		m.confirm(j)
	default:
		if value, ok := editText(m.shell, key, text); ok {
			m.shell = value
		}
	}
	return nil
}

// operationsSent reads the output of c8y: one operation on each line. A device without one got
// no operation
func (m *model) operationsSent(j *job, output string) tea.Cmd {
	cmd := j.commands[0]
	created := map[string]Item{}
	for line := range strings.Lines(output) {
		doc := []byte(strings.TrimSpace(line))
		if device := gjson.GetBytes(doc, "deviceId").String(); device != "" {
			created[device] = Item{ID: gjson.GetBytes(doc, "id").String(), Status: gjson.GetBytes(doc, "status").String(), Doc: doc}
		}
	}
	var missing []Row
	for _, row := range cmd.Rows {
		if item, ok := created[row.ID]; ok {
			j.sent = append(j.sent, sent{row, item})
		} else {
			missing = append(missing, row)
		}
	}
	j.state = jobDone
	if m.session.Dry {
		return tea.Batch(m.notify(noticeGood, "Dry run, nothing was sent: "+cmd.Sentence()), m.nextJob())
	}
	var note tea.Cmd
	if len(missing) > 0 || j.errs[0] != nil {
		j.state = jobFailed
		if len(missing) > 0 {
			open := cmd
			open.Rows = missing
			j.open = []Command{open}
			if j.errs[0] != nil {
				j.problems = append(j.problems, "Look at the operations of these devices before you try again, as one could have been created")
			}
		}
		note = m.notify(noticeError, fmt.Sprintf("Not sent to %s. Press c for details", plural(len(missing), "device")))
	}
	for _, s := range j.sent {
		m.outdated(devicesList, s.row.ID)
	}
	j.followUntil = m.now().Add(followTime)
	if len(j.sent) > 0 && m.popup == noPopup {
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
					m.outdated(devicesList, j.sent[i].row.ID)
				}
				j.sent[i].item = item
			}
		}
	}
	if j.unfinished() > 0 {
		return m.poll(j)
	}
	if m.popup == resultPopup && m.result == j {
		return nil // it is on the screen
	}
	failed := 0
	for _, s := range j.sent {
		if s.item.Status == "FAILED" {
			failed++
		}
	}
	label := j.commands[0].Label
	if failed > 0 {
		return m.notify(noticeError, fmt.Sprintf("%s: failed on %d of %s. Press c for details", label, failed, plural(len(j.sent), "device")))
	}
	return m.notify(noticeGood, fmt.Sprintf("%s: successful on %s   c shows the details", label, plural(len(j.sent), "device")))
}

func (m *model) resultKey(key string) tea.Cmd {
	switch key {
	case "s":
		rows := make([]Row, 0, len(m.result.sent))
		for _, s := range m.result.sent {
			rows = append(rows, s.row)
		}
		m.popup = noPopup
		return m.startOperation(rows, true)
	case "c":
		m.showCommands, m.scroll = !m.showCommands, 0
	case "esc", "enter", "q":
		m.popup = noPopup
	default:
		m.scrollKey(key)
	}
	return nil
}
