package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/tidwall/gjson"
	"golang.org/x/sync/errgroup"
)

type jobState int

const (
	jobWaiting jobState = iota
	jobRunning
	jobChecking // the list is loaded again, to see what was really changed
	jobDone
	jobFailed
)

// job is what the user confirmed in one dialog. Jobs run in the background, one after the other
type job struct {
	list     list
	commands []Command
	state    jobState
	errs     []error   // one for each command which was run
	open     []Command // what is not done
	problems []string  // other reasons why the job failed
	stop     bool
	undoes   *job               // the job which this one takes back
	then     func(*job) tea.Cmd // goes on when everything was done
	undone   bool
	retried  bool

	// the command which runs is done in parts
	done    int      // rows of the parts which are finished
	failed  []string // messages of the parts
	outputs []string // of each command
	doubt   []Row    // rows of failed parts, and the ones which were not started
	checked bool
	verify  bool            // the rows in doubt are read
	still   map[string]bool // rows which are not as wanted

	// a change of the JSON
	conflicts []string // fields which somebody else changed meanwhile
	after     []byte   // the JSON after the change
	afterErr  error

	// operations
	sent        []sent
	followUntil time.Time
	polls       int
	pollErr     error
}

type (
	doneMsg struct {
		output string
		err    error
	}
	// verifiedMsg has the rows which are not as they should be
	verifiedMsg struct {
		job  *job
		open map[string]bool
		err  error
	}
	// afterMsg has the JSON after a change
	afterMsg struct {
		job *job
		doc []byte
		err error
	}
)

func (j *job) finished() bool { return j.state == jobDone || j.state == jobFailed }

// notDone returns the rows of a command which were not changed
func (j *job) notDone(cmd Command) []Row {
	for _, open := range j.open {
		if open.Kind == cmd.Kind && open.Group.ID == cmd.Group.ID && slices.Equal(open.Do, cmd.Do) && open.Label == cmd.Label {
			return open.Rows
		}
	}
	return nil
}

// changedMembers returns the rows whose groups had to change
func (j *job) changedMembers() []Row {
	var rows []Row
	for _, cmd := range j.commands {
		if cmd.changesGroups() {
			rows = append(rows, cmd.Rows...)
		}
	}
	return rows
}

// sends is true if the job creates operations
func (j *job) sends() bool { return j.commands[0].Kind == sendOperation }

// final is true if the job can't be taken back
func (j *job) final() bool {
	return !slices.ContainsFunc(j.commands, func(c Command) bool {
		return c.Kind != sendOperation && (c.Kind != doAction || len(c.Back) > 0)
	})
}

func (j *job) size() (done, all int) {
	for i, cmd := range j.commands {
		if i < len(j.errs) {
			done += len(cmd.Rows)
		}
		all += len(cmd.Rows)
	}
	return done + j.done, all
}

func (j *job) sentence() string { return j.join(Command.Sentence) }
func (j *job) join(text func(Command) string) string {
	parts := make([]string, 0, len(j.commands))
	for _, cmd := range j.commands {
		parts = append(parts, text(cmd))
	}
	return strings.Join(parts, ", ")
}

// busy is true if a row is changed by a job which is not finished
func (m *model) busy(l list, id string) bool {
	for _, j := range m.jobs {
		if j.list != l || j.finished() {
			continue
		}
		for _, cmd := range j.commands {
			if slices.ContainsFunc(cmd.Rows, func(row Row) bool { return row.ID == id }) {
				return true
			}
		}
	}
	return false
}

func (m *model) anyBusy(l list, rows []Row) bool {
	return slices.ContainsFunc(rows, func(row Row) bool { return m.busy(l, row.ID) })
}

// current is the job which runs, or nil
func (m *model) current() *job {
	for _, j := range m.jobs {
		if j.state == jobRunning || j.state == jobChecking {
			return j
		}
	}
	return nil
}

// apply starts the job of the dialog, or lets it wait for the ones before
func (m *model) apply(j *job) tea.Cmd {
	m.jobs = append(m.jobs, j)
	if j.undoes != nil {
		j.undoes.undone = true
	}
	return m.nextJob()
}

func (m *model) nextJob() tea.Cmd {
	if m.current() != nil || m.quitting {
		return nil
	}
	for _, j := range m.jobs {
		if j.state == jobWaiting {
			j.state = jobRunning
			return m.runStep(j)
		}
	}
	return nil
}

func (m *model) runStep(j *job) tea.Cmd {
	cmd, backend := j.commands[len(j.errs)].chunk(j.done), m.backend
	if j.done == 0 {
		j.outputs = append(j.outputs, "")
	}
	return func() tea.Msg { output, err := backend.Run(cmd.Args(), cmd.Stdin()); return doneMsg{output, err} }
}

func (m *model) commandDone(msg doneMsg) tea.Cmd {
	j := m.current()
	whole := j.commands[len(j.errs)]
	part := whole.chunk(j.done)
	j.outputs[len(j.errs)] += msg.output
	if msg.err != nil {
		for _, line := range strings.Split(msg.err.Error(), "\n") {
			if len(j.failed) < 20 && !slices.Contains(j.failed, line) {
				j.failed = append(j.failed, line)
			}
		}
		if !whole.New || len(part.Rows) == 1 {
			j.doubt = append(j.doubt, part.Rows...)
		} else {
			// c8y prints what it created
			j.doubt = append(j.doubt, notCreated(part.Rows, msg.output)...)
		}
	}
	j.done += max(1, len(part.Rows))
	rest := whole.Rows[min(j.done, len(whole.Rows)):]
	if len(rest) > 0 && !j.stop && whole.Kind != editDoc {
		return m.runStep(j)
	}
	if whole.Kind != editDoc && len(rest) > 0 {
		j.doubt = append(j.doubt, rest...)
		j.failed = append(j.failed, fmt.Sprintf("Stopped before %s", plural(len(rest), whole.noun())))
	}
	var err error
	if len(j.failed) > 0 {
		err = errors.New(strings.Join(j.failed, "\n"))
	}
	j.errs = append(j.errs, err)
	j.done, j.failed = 0, nil
	if len(j.errs) < len(j.commands) && !j.stop {
		return m.runStep(j)
	}
	if m.quitting {
		return tea.Quit
	}
	if j.sends() {
		return m.operationsSent(j)
	}
	j.state = jobChecking
	p := m.pages[j.list]
	m.othersOld(j.list)
	for _, cmd := range j.commands {
		for _, row := range cmd.Rows {
			m.outdated(j.list, row.ID)
		}
		for _, id := range cmd.Changes {
			m.outdated(devicesList, id)
		}
	}
	if j.commands[0].Kind == editDoc {
		id, backend := j.commands[0].Rows[0].ID, m.backend
		return tea.Batch(p.load(), func() tea.Msg { doc, err := backend.Doc(j.list, id); return afterMsg{j, doc, err} })
	}
	for _, row := range j.changedMembers() {
		delete(p.member, row.ID)
	}
	if j.commands[0].Kind == doAction {
		return tea.Batch(p.load(), m.verify(j))
	}
	return p.load()
}

func without(rows, others []Row) []Row {
	ids := map[string]bool{}
	for _, row := range others {
		ids[row.ID] = true
	}
	return slices.DeleteFunc(slices.Clone(rows), func(row Row) bool { return ids[row.ID] })
}

// back returns the commands which take the change of these rows back
func (c Command) back(rows []Row) []Command {
	var found []Command
	for _, back := range c.Back {
		if back.Rows = without(back.Rows, without(back.Rows, rows)); len(back.Rows) > 0 {
			found = append(found, back)
		}
	}
	return found
}

// othersOld lets the other lists be read again when they are shown, as a change can have effects
// there, e.g. the alarms of a deleted device
func (m *model) othersOld(l list) {
	for _, p := range m.pages {
		if p.list != l {
			p.old = p.loaded
		}
	}
}

// notCreated returns the rows which are not in the output of c8y
func notCreated(rows []Row, output string) []Row {
	made := map[string]bool{}
	for line := range strings.Lines(output) {
		for _, name := range []string{"id", "name", "userName", "key"} {
			made[gjson.Get(line, name).String()] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(rows), func(row Row) bool { return made[row.ID] })
}

// verify reads the rows of a failed command, to see which of them were changed
func (m *model) verify(j *job) tea.Cmd {
	doubt, backend := j.doubt, m.backend
	want := func(row Row) func([]byte, bool) bool {
		for _, cmd := range j.commands {
			if slices.ContainsFunc(cmd.Rows, func(r Row) bool { return r.ID == row.ID }) && !cmd.New {
				return cmd.Want
			}
		}
		return nil
	}
	return func() tea.Msg {
		msg := verifiedMsg{job: j, open: map[string]bool{}}
		var mu sync.Mutex
		var tasks errgroup.Group
		tasks.SetLimit(maxReads)
		for _, row := range doubt {
			tasks.Go(func() error {
				open, err := true, error(nil)
				if check := want(row); check != nil {
					var doc []byte
					doc, err = backend.Doc(j.list, row.ID)
					if gone := errors.Is(err, errGone); gone || err == nil {
						open, err = !check(doc, !gone), nil
					}
				}
				mu.Lock()
				defer mu.Unlock()
				if open {
					msg.open[row.ID] = true
				}
				return err
			})
		}
		msg.err = tasks.Wait()
		return msg
	}
}

// checkJob finishes the job when everything it changed was read again. The exit code is not
// enough: c8y changes some of the rows, and stops after a number of errors
func (m *model) checkJob() tea.Cmd {
	j := m.current()
	if j == nil || j.state != jobChecking || m.pages[j.list].loading {
		return nil
	}
	if j.commands[0].Kind == doAction && !j.checked {
		return nil
	}
	if j.commands[0].Kind == editDoc && j.after == nil && j.afterErr == nil {
		return nil
	}
	p := m.pages[j.list]
	if p.loadErr == nil && slices.ContainsFunc(j.changedMembers(), func(row Row) bool { return !p.hasMember(row.ID) }) {
		return nil
	}
	switch {
	case j.commands[0].Kind == doAction:
		if m.session.Dry {
			break
		}
		for i, cmd := range j.commands {
			rest := cmd
			rest.Rows = nil
			for _, row := range cmd.Rows {
				if j.still[row.ID] || i >= len(j.errs) {
					rest.Rows = append(rest.Rows, row)
				}
			}
			if len(rest.Rows) > 0 {
				rest.Back = rest.back(rest.Rows)
				j.open = append(j.open, rest)
			}
		}
		if len(j.open) == 0 && len(j.problems) == 0 {
			// an error, but everything is as it should be, e.g. a device which was deleted before
			for i := range j.errs {
				j.errs[i] = nil
			}
		}
	case j.commands[0].Kind == editDoc:
		if j.afterErr != nil {
			j.problems = append(j.problems, "The result was not checked: "+clean(j.afterErr.Error()))
		} else if names := notApplied(j.commands[0].Body, j.after); len(names) > 0 && !m.session.Dry {
			j.open = j.commands
			j.problems = append(j.problems, "Different from what was sent: "+clean(strings.Join(names, ", ")))
		}
	case p.loadErr != nil:
		j.problems = append(j.problems, "The result was not checked: "+clean(p.loadErr.Error()))
	case !m.session.Dry:
		j.open = unfinished(j.commands, p.all, p.member)
		for _, row := range j.changedMembers() {
			if err := p.memberErr[row.ID]; err != nil {
				j.problems = append(j.problems, fmt.Sprintf("Could not check the %ss of %s: %s", p.groupNoun(), row.Title, clean(err.Error())))
			}
		}
	}
	skipped := len(j.commands) - len(j.errs)
	j.state = jobDone
	if len(j.open) > 0 || len(j.problems) > 0 || skipped > 0 || slices.ContainsFunc(j.errs, func(err error) bool { return err != nil }) {
		j.state = jobFailed
	}

	var cmd tea.Cmd
	switch {
	case j.state == jobFailed && j.stop:
		cmd = m.notify(noticeError, "Stopped. Press c to see what was changed")
	case j.state == jobFailed:
		cmd = m.notify(noticeError, "Not everything was changed: "+j.sentence()+". Press c for details")
	case m.session.Dry:
		cmd = m.notify(noticeGood, "Dry run, nothing was changed: "+j.sentence())
	default:
		text := j.join(Command.Done)
		if j.undoes == nil && !j.final() {
			text += "   u to undo"
		}
		cmd = m.notify(noticeGood, text)
	}
	if j.then != nil && j.state == jobDone && !m.session.Dry {
		cmd = tea.Batch(cmd, j.then(j))
	}
	return tea.Batch(cmd, m.nextJob())
}

// undo proposes the opposite of the last job which was not taken back yet
func (m *model) undo() tea.Cmd {
	for _, j := range slices.Backward(m.jobs) {
		// an operation can't be taken back
		if j.undone || j.undoes != nil || m.session.Dry || j.final() {
			continue
		}
		if !j.finished() {
			return m.notify(noticeInfo, "The last change is still running")
		}
		if cmd := j.commands[0]; cmd.Kind == editDoc {
			if j.state == jobFailed {
				j.undone = true
				continue
			}
			if m.anyBusy(j.list, cmd.Rows) {
				return m.notify(noticeInfo, "This is still being changed")
			}
			// compared with the server first, as it can have changed again
			return m.propose(edit{list: j.list, row: cmd.Rows[0], base: cmd.Body, body: cmd.Undo, undoes: j})
		}
		commands := m.opposite(j)
		if len(commands) == 0 {
			j.undone = true
			continue
		}
		for _, cmd := range commands {
			if cmd.removes() && !m.session.canDelete() {
				return m.notify(noticeError, m.noRemoving(m.pages[j.list]))
			}
			if m.anyBusy(j.list, cmd.Rows) {
				return m.notify(noticeInfo, "These are still being changed")
			}
		}
		m.confirm(&job{list: j.list, commands: commands, undoes: j})
		return nil
	}
	return m.notify(noticeInfo, "Nothing to undo")
}

// canUndo is true if there is a change which was not taken back. Operations can't be
func (m *model) canUndo() bool {
	return slices.ContainsFunc(m.jobs, func(j *job) bool {
		return !j.undone && j.undoes == nil && !j.final()
	})
}

// opposite returns the commands to take a job back. Rows which were not changed, or were changed
// again by somebody else, are left out
func (m *model) opposite(j *job) []Command {
	p := m.pages[j.list]
	var adds, others []Command
	for _, cmd := range j.commands[:len(j.errs)] {
		failed := j.notDone(cmd)
		if cmd.Kind == doAction {
			others = append(others, cmd.back(without(cmd.Rows, failed))...)
			continue
		}
		back := Command{Kind: cmd.Kind.opposite(), Group: cmd.Group}
		var rows []Row
		for _, row := range cmd.Rows {
			if !slices.ContainsFunc(failed, func(f Row) bool { return f.ID == row.ID }) {
				rows = append(rows, row)
			}
		}
		check := back
		check.Rows = rows
		if open := unfinished([]Command{check}, p.all, p.member); len(open) > 0 {
			back.Rows = open[0].Rows
		}
		if len(back.Rows) == 0 {
			continue
		}
		if !back.changesGroups() && len(back.Rows) > 1 {
			back.Workers = m.session.Workers
		}
		if back.removes() {
			others = append(others, back)
		} else {
			adds = append(adds, back)
		}
	}
	return append(adds, others...)
}

// retry proposes again what is not done of the last failed job
func (m *model) retry() tea.Cmd {
	for _, j := range slices.Backward(m.jobs) {
		if j.state != jobFailed || j.retried || len(j.open) == 0 {
			continue
		}
		for _, cmd := range j.open {
			if m.anyBusy(j.list, cmd.Rows) {
				return m.notify(noticeInfo, "These are still being changed")
			}
		}
		m.confirm(&job{list: j.list, commands: j.open, undoes: j.undoes, conflicts: j.conflicts, then: j.then})
		m.retries = j
		return nil
	}
	return m.notify(noticeInfo, "Nothing to try again")
}

// stopJobs starts no further command. The one which runs can't be taken back
func (m *model) stopJobs() {
	for _, j := range m.jobs {
		if j.state == jobWaiting {
			j.state, j.stop = jobFailed, true
			j.open = j.commands
		} else if j.state == jobRunning {
			j.stop = true
		}
	}
}

// exitReport is for the terminal after the screen is closed: what was not done because the user
// left, and the commands if the user wanted to see them
func (m *model) exitReport() []string {
	var lines []string
	for _, j := range m.jobs {
		if j.finished() {
			continue
		}
		for i, cmd := range j.commands {
			switch {
			case i >= len(j.errs) && (j.state == jobWaiting || j.stop):
				lines = append(lines, "Not started: "+cmd.Sentence())
			case i >= len(j.errs):
				lines = append(lines, "Not finished: "+cmd.Sentence())
			case j.errs[i] != nil:
				lines = append(lines, "Failed: "+cmd.Sentence()+": "+clean(strings.ReplaceAll(j.errs[i].Error(), "\n", "; ")))
			default:
				lines = append(lines, "Not checked: "+cmd.Sentence())
			}
		}
	}
	if ran := m.commandsRun(); m.showCommands && len(ran) > 0 {
		lines = append(lines, "Commands which were run:")
		for _, line := range ran {
			lines = append(lines, "  "+line)
		}
	}
	return lines
}

func (m *model) commandsRun() []string {
	var lines []string
	for _, j := range m.jobs {
		for i, cmd := range j.commands {
			if i < len(j.errs) || (i == len(j.errs) && j.state == jobRunning) {
				lines = append(lines, cmd.String())
			}
		}
	}
	return lines
}
