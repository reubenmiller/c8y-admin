package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

type changeKind int

const (
	doAction changeKind = iota // described by Do
	enableUser
	disableUser
	addToGroup
	removeFromGroup
	subscribeApp
	unsubscribeApp
	editDoc
	sendOperation
)

// Command is one c8y command, and the change it should make to each of its rows
type Command struct {
	Kind  changeKind
	Group Group
	Rows  []Row
	// Workers is the number of users to change at the same time. 0 is the setting of c8y
	Workers int

	// only for editDoc and sendOperation
	List    list
	Label   string   // what the operation does
	Body    []field  // the fields to send
	Undo    []field  // the values before the change
	Preview []string // lines which start with "+", "-" or a space

	// only for doAction
	Do    []string         // the arguments. "{}" is for the rows
	Input func(Row) string // what c8y gets for a row, if it is not the id
	Say   string           // e.g. "Clear %s"
	Past  string           // e.g. "Cleared %s"
	Sign  string           // symAdd or symRemove
	Gone  bool             // deletes the rows
	New   bool             // creates the rows. Their id is what the user typed
	Facts [][2]string      // names and values which are shown in the dialog
	Warn  string           // is shown in the dialog
	Note  string           // the same, but nothing to worry about
	Back  []Command        // takes it back. Empty if that is not possible
	// Want is true if the JSON of a row is as it should be. It is only used after an error, as
	// c8y does not say which of the rows failed
	Want func(doc []byte, exists bool) bool
}

// placeholder stands for the rows in Command.Do
const placeholder = "{}"

func (c Command) input(row Row) string {
	if c.Input != nil {
		return c.Input(row)
	}
	return row.ID
}

// userWorkers is used for updates of many users. Changes of groups run one after the other, as
// it is not known how a tenant handles several changes of one group at the same time
const userWorkers = 5

var editCommands = map[list]string{usersList: "users", deviceUsersList: "users", tenantsList: "tenants",
	devicesList: "inventory", deviceGroupsList: "inventory"}

// Args returns the arguments for c8y. The user confirms the commands on the screen, so
// --force turns off the second question
func (c Command) Args() []string {
	ids := make([]string, 0, len(c.Rows))
	for _, u := range c.Rows {
		ids = append(ids, csvValue(c.input(u)))
	}
	list := strings.Join(ids, ",")
	if len(ids) > 1 {
		list = c.pipeOr(list)
	}
	switch c.Kind {
	case doAction:
		args := slices.Clone(c.Do)
		for i := range args {
			if args[i] == placeholder {
				args[i] = list
				if len(c.Rows) == 1 && c.New {
					args[i] = c.input(c.Rows[0]) // a name, which is not a list
				}
			}
		}
		if len(c.Rows) > 1 && c.Workers > 0 {
			args = append(args, "--workers", strconv.Itoa(c.Workers))
		}
		return append(args, "--force")
	case editDoc:
		// --template would change large numbers, as it calculates with floats
		return []string{editCommands[c.List], "update", "--id", list, "--data", string(object(c.Body)), "--force"}
	case sendOperation:
		return []string{"operations", "create", "--device", list, "--data", string(object(c.Body)), "--output", "json", "--compact", "--force"}
	case enableUser, disableUser:
		args := []string{"users", "update", "--id", list, fmt.Sprintf("--enabled=%v", c.Kind == enableUser)}
		if c.Workers > 0 {
			args = append(args, "--workers", strconv.Itoa(c.Workers))
		}
		return append(args, "--force")
	case addToGroup:
		return []string{"userreferences", "addUserToGroup", "--group", groupRef(c.Group), "--user", list, "--force"}
	case subscribeApp:
		return []string{"tenants", "applications", "enable", "--tenant", list, "--application", groupRef(c.Group), "--force"}
	case unsubscribeApp:
		return []string{"tenants", "applications", "disable", "--tenant", list, "--application", groupRef(c.Group), "--force"}
	default:
		return []string{"userreferences", "deleteUserFromGroup", "--group", groupRef(c.Group), "--user", list, "--force"}
	}
}

// pipeOr returns "-" for the commands which take only one row in all versions, but read more from
// a pipe
func (c Command) pipeOr(list string) string {
	if c.Kind == subscribeApp || c.Kind == unsubscribeApp || c.Kind == sendOperation || c.Kind == doAction {
		return "-"
	}
	return list
}

// Stdin is the input of the command: one id on each line
func (c Command) Stdin() string {
	if len(c.Rows) < 2 || c.pipeOr("") == "" {
		return ""
	}
	var lines strings.Builder
	for _, row := range c.Rows {
		lines.WriteString(c.input(row) + "\n")
	}
	return lines.String()
}

// String returns the command as it can be pasted in a shell
func (c Command) String() string {
	var words []string
	more := 0
	if len(c.Rows) > maxShown {
		more = len(c.Rows) - maxShown
		c.Rows = c.Rows[:maxShown]
	}
	if input := c.Stdin(); input != "" {
		words = append(words, "printf", `'%s\n'`)
		for line := range strings.Lines(input) {
			words = append(words, shellQuote(strings.TrimSuffix(line, "\n")))
		}
		if more > 0 {
			words = append(words, fmt.Sprintf("...%d more", more))
			more = 0
		}
		words = append(words, "|")
	}
	words = append(words, "c8y")
	for _, arg := range c.Args() {
		words = append(words, shellQuote(arg))
	}
	if more > 0 {
		words = append(words, fmt.Sprintf("# and %d more", more))
	}
	return clean(strings.Join(words, " "))
}

// maxShown is the number of rows in the text of a command. More are only counted
const maxShown = 100

// chunk is a part of the command, so a long one shows its progress and can be stopped
func (c Command) chunk(from int) Command {
	if c.Kind != editDoc {
		c.Rows = c.Rows[from:min(len(c.Rows), from+chunkSize)]
	}
	return c
}

const chunkSize = 50

// Sentence says what the command does, e.g. "Add 2 users to readers"
func (c Command) Sentence() string {
	rows := plural(len(c.Rows), c.noun())
	switch c.Kind {
	case doAction:
		return c.text(c.Say)
	case editDoc:
		return "Change the JSON of " + titles(c.Rows)
	case sendOperation:
		if len(c.Rows) == 1 {
			rows = c.Rows[0].Title
		}
		return fmt.Sprintf("Send %q to %s", c.Label, rows)
	case enableUser:
		return "Enable " + rows
	case disableUser:
		return "Disable " + rows
	case addToGroup:
		return fmt.Sprintf("Add %s to %s", rows, c.Group.Label())
	case subscribeApp:
		return fmt.Sprintf("Subscribe %s to %s", rows, c.Group.Label())
	case unsubscribeApp:
		return fmt.Sprintf("Unsubscribe %s from %s", rows, c.Group.Label())
	default:
		return fmt.Sprintf("Remove %s from %s", rows, c.Group.Label())
	}
}

// Done says what the command did, e.g. "Added 2 users to readers"
func (c Command) Done() string {
	if c.Kind == doAction {
		return c.text(c.Past)
	}
	verb, rest, _ := strings.Cut(c.Sentence(), " ")
	past := map[string]string{"Enable": "Enabled", "Disable": "Disabled", "Add": "Added", "Remove": "Removed",
		"Subscribe": "Subscribed", "Unsubscribe": "Unsubscribed", "Change": "Changed", "Send": "Sent"}
	return past[verb] + " " + rest
}

func (k changeKind) opposite() changeKind {
	return map[changeKind]changeKind{enableUser: disableUser, disableUser: enableUser, addToGroup: removeFromGroup,
		removeFromGroup: addToGroup, subscribeApp: unsubscribeApp, unsubscribeApp: subscribeApp}[k]
}

// removes is true if the command takes a group or an application away
func (c Command) removes() bool { return c.Kind == removeFromGroup || c.Kind == unsubscribeApp }

// changesGroups is true if the command changes the groups of its rows, not their state
func (c Command) changesGroups() bool {
	return c.Kind != enableUser && c.Kind != disableUser && c.Kind != editDoc && c.Kind != sendOperation && c.Kind != doAction
}

// text puts the rows in a sentence
func (c Command) text(s string) string {
	return strings.ReplaceAll(s, "%s", quote(c.Rows, c.List.noun()))
}

// noun is what the rows of the command are
func (c Command) noun() string {
	if c.Kind == editDoc || c.Kind == sendOperation || c.Kind == doAction {
		return c.List.noun()
	}
	if c.Kind == subscribeApp || c.Kind == unsubscribeApp {
		return "tenant"
	}
	return "user"
}

// planEnabled returns the command which sets the state of the users which don't have it yet
func planEnabled(rows []Row, enabled bool, workers int) []Command {
	cmd := Command{Kind: disableUser}
	if enabled {
		cmd.Kind = enableUser
	}
	for _, u := range rows {
		if u.On != enabled {
			cmd.Rows = append(cmd.Rows, u)
		}
	}
	if len(cmd.Rows) == 0 {
		return nil
	}
	if len(cmd.Rows) > 1 {
		cmd.Workers = workers
	}
	return []Command{cmd}
}

// planGroups returns the commands for the wanted groups. There is one command for each group,
// as c8y v2.60.0 only uses the first of several groups. Rows which are already in (or not in)
// a group are left out. A group which is not in want is not changed
func planGroups(l list, rows []Row, groups []Group, member map[string][]string, want map[string]bool) []Command {
	addKind, removeKind := addToGroup, removeFromGroup
	if l == tenantsList {
		addKind, removeKind = subscribeApp, unsubscribeApp
	}
	var adds, removes []Command
	for _, g := range groups {
		in, ok := want[g.ID]
		if !ok {
			continue
		}
		cmd := Command{Kind: removeKind, Group: g}
		if in {
			cmd.Kind = addKind
		}
		for _, u := range rows {
			if slices.Contains(member[u.ID], g.ID) != in {
				cmd.Rows = append(cmd.Rows, u)
			}
		}
		if len(cmd.Rows) == 0 {
			continue
		}
		if in {
			adds = append(adds, cmd)
		} else {
			removes = append(removes, cmd)
		}
	}
	// add first: a user who moves to another group is never without one
	return append(adds, removes...)
}

// unfinished returns the changes which are not visible in the reloaded users
func unfinished(cmds []Command, rows []Row, member map[string][]string) []Command {
	byID := map[string]Row{}
	for _, u := range rows {
		byID[u.ID] = u
	}
	var open []Command
	for _, cmd := range cmds {
		rest := Command{Kind: cmd.Kind, Group: cmd.Group, Workers: cmd.Workers}
		for _, u := range cmd.Rows {
			now, exists := byID[u.ID]
			groups, known := member[u.ID]
			done := false
			switch cmd.Kind {
			case enableUser:
				done = exists && now.On
			case disableUser:
				done = exists && !now.On
			case addToGroup, subscribeApp:
				done = known && slices.Contains(groups, cmd.Group.ID)
			case removeFromGroup, unsubscribeApp:
				done = known && !slices.Contains(groups, cmd.Group.ID)
			}
			if !done {
				rest.Rows = append(rest.Rows, u)
			}
		}
		if len(rest.Rows) > 0 {
			open = append(open, rest)
		}
	}
	return open
}

// groupRef returns the name of the group if c8y reads it as a plain name, otherwise the id
func groupRef(g Group) string {
	plain := !g.SameName && g.Name != "" && strings.Trim(g.Name, "0123456789") != ""
	for _, r := range g.Name {
		if !(r == ' ' || r == '-' || r == '_' || r == '.' ||
			(r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')) {
			plain = false
		}
	}
	if !plain || strings.TrimSpace(g.Name) != g.Name || strings.HasPrefix(g.Name, "-") {
		return g.ID
	}
	return g.Name
}

// csvValue quotes one value of a comma-separated flag
func csvValue(s string) string {
	if strings.ContainsAny(s, ",\"\n\r") {
		return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
	}
	return s
}

func shellQuote(s string) string {
	safe := func(r rune) bool {
		return strings.ContainsRune("@%+=:,./-_", r) ||
			(r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
	}
	if s != "" && strings.IndexFunc(s, func(r rune) bool { return !safe(r) }) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", word)
	}
	return fmt.Sprintf("%d %s", n, many(word))
}

func many(word string) string { return word + "s" }
