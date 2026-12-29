package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/tidwall/gjson"
)

const (
	passthrough = "PASSTHROUGH"
	noAccess    = emptyNote("Remote access is not available in this tenant")
	// quickEnd is the time in which a connection fails, so that its message is kept on the screen
	quickEnd = 10 * time.Second
)

func accessSpec() sectionSpec {
	return sectionSpec{empty: "No remote access configuration for this device", read: readAccess, line: (*model).accessLine,
		menu: (*model).accessMenu, slow: true}
}

// readAccess reads the configurations. They can have secrets, so only the known fields are kept
func readAccess(b Backend, device string, _ []byte) ([]Item, error) {
	body, err := b.Read("/service/remoteaccess/devices/"+url.PathEscape(device)+"/configurations", nil)
	if errors.Is(err, errGone) {
		return nil, noAccess
	}
	if err != nil {
		return nil, err
	}
	var items []Item
	for _, config := range gjson.ParseBytes(body).Array() {
		login := text(config, "credentials.type")
		if login == "" {
			login = text(config, "credentialsType")
		}
		user := text(config, "credentials.username")
		if user == "" {
			user = text(config, "username")
		}
		var safe []field
		add := func(name, value string) {
			if value != "" {
				safe = append(safe, field{name, marshal(value)})
			}
		}
		for _, name := range []string{"id", "name", "protocol", "hostname", "port"} {
			add(name, text(config, name))
		}
		add("credentialsType", login)
		add("username", user)
		items = append(items, Item{ID: text(config, "id"), Title: text(config, "name"), Kind: text(config, "protocol"), Doc: object(safe)})
	}
	return items, nil
}

func protocolName(protocol string) string {
	if protocol == passthrough {
		return "Passthrough"
	}
	return protocol
}

func loginName(kind string) string {
	switch kind {
	case "NONE":
		return "nothing stored"
	case "USER_PASS":
		return "user and password"
	case "PASS_ONLY":
		return "password"
	case "KEY_PAIR":
		return "user and key"
	case "CERTIFICATE":
		return "certificate"
	}
	return strings.ToLower(strings.ReplaceAll(kind, "_", " "))
}

func address(doc gjson.Result) string {
	host, port := text(doc, "hostname"), text(doc, "port")
	if port == "" {
		return host
	}
	return net.JoinHostPort(host, port)
}

func (m *model) accessLine(item *Item, cursor bool, width int) string {
	protocol, where, login := 11, max(15, width*28/100), 17
	if width < 56 {
		login = 0
	}
	name := max(8, width-protocol-where-login-6)
	cells := []cell{{text: "Name", wide: name}, {text: "Protocol", wide: protocol, style: fg(m.theme.info)}, {text: "Address", wide: where},
		{text: "Login", wide: login, style: fg(m.theme.subtle)}}
	if item == nil {
		return m.tableNames(width, cells...)
	}
	doc := gjson.ParseBytes(item.Doc)
	cells[0].text, cells[1].text, cells[2].text = item.Title, protocolName(item.Kind), address(doc)
	cells[3].text = loginName(text(doc, "credentialsType"))
	return m.tableLine(cursor, width, cells...)
}

func (m *model) accessMenu(selected *Item) []menuItem {
	if d := m.details[m.open.key]; d != nil && d.parts[accessSection] != nil && errors.Is(d.parts[accessSection].err, noAccess) {
		return nil
	}
	device := m.openDevice()
	add := menuItem{key: "n", label: "New passthrough", short: "new", do: func() tea.Cmd { return m.newPassthrough(device) }}
	if selected == nil {
		return []menuItem{add}
	}
	item := *selected
	var items []menuItem
	if item.Kind == passthrough {
		items = []menuItem{{key: "enter", label: "Connect with SSH", short: "connect", do: func() tea.Cmd { return m.ssh(device, item, "") }},
			{key: "U", label: "Connect as another user", do: func() tea.Cmd { return m.askUser(device, item) }}}
	} else {
		items = []menuItem{{key: "enter", label: "Open in the browser", short: "open", reads: true, do: func() tea.Cmd { return m.openAccess(device) }}}
	}
	return append(items, add,
		menuItem{key: "D", label: "Delete", short: "delete", deletes: true, do: func() tea.Cmd { return m.deleteAccess(device, item) }})
}

// openAccess opens the page of the web UI, which has a viewer for the other protocols
func (m *model) openAccess(device Row) tea.Cmd {
	done := "Opened the remote access page of " + device.Title + " in the browser"
	if m.session.Dry {
		done = "Dry run, no browser was opened"
	}
	return m.runAndReport("Opening the browser", done, "Could not open the browser",
		[]string{"applications", "open", "--application", "devicemanagement", "--device", device.ID, "--page", "remote_access"}, nil)
}

// sshArgs chooses the configuration by its id, as two can have the same name
func sshArgs(device Row, item Item, user string) []string {
	config := item.ID
	if strings.Trim(config, "0123456789") != "" || config == "" {
		config = gjson.GetBytes(item.Doc, "name").String() // c8y only takes numbers as ids
	}
	args := []string{"remoteaccess", "connect", "ssh", "--device", device.ID, "--configuration", config}
	if user != "" {
		args = append(args, "--user", user)
	}
	return args
}

// ssh gives the terminal to c8y, which starts ssh through the tenant
func (m *model) ssh(device Row, item Item, user string) tea.Cmd {
	if m.session.Dry {
		return m.notify(noticeGood, "Dry run, no connection was opened")
	}
	cmd, err := m.backend.Command(sshArgs(device, item, user)...)
	if err != nil {
		return m.notify(noticeError, "Could not start SSH: "+err.Error())
	}
	return m.connect(cmd)
}

func isUser(name string) error {
	if strings.HasPrefix(name, "-") || strings.ContainsAny(name, " \t@") {
		return errors.New("must be a user name of the device")
	}
	return nil
}

func (m *model) askUser(device Row, item Item) tea.Cmd {
	m.ask(form{title: "Connect to " + device.Title, button: "Connect",
		fields: []formField{{name: "user", label: "User", needed: true, hint: "user of the device, e.g. root",
			value: gjson.GetBytes(item.Doc, "username").String(), check: isUser}},
		note: "SSH asks for the password in the terminal, if the device wants one.",
		done: func(f *form) tea.Cmd { return m.ssh(device, item, f.value("user")) }})
	return nil
}

// sshMsg comes when the connection ended
type sshMsg struct {
	err   error
	quick bool
}

func (m *model) sshEnded(msg sshMsg) tea.Cmd {
	// after a long session the code is from the last command on the device
	if msg.err == nil || !msg.quick {
		return nil
	}
	return m.notify(noticeError, "The SSH connection failed: "+msg.err.Error())
}

// terminalCommand runs a command in the terminal. If it fails at once, its message would be gone
// with the screen, so it waits for enter
type terminalCommand struct {
	*exec.Cmd
	quick bool
}

func (c *terminalCommand) SetStdin(r io.Reader) {
	if c.Stdin == nil {
		c.Stdin = r
	}
}

func (c *terminalCommand) SetStdout(w io.Writer) {
	if c.Stdout == nil {
		c.Stdout = w
	}
}

func (c *terminalCommand) SetStderr(w io.Writer) {
	if c.Stderr == nil {
		c.Stderr = w
	}
}

func (c *terminalCommand) Run() error {
	start := time.Now()
	err := c.Cmd.Run()
	if c.quick = err != nil && time.Since(start) < quickEnd; c.quick {
		_, _ = fmt.Fprint(c.Stderr, "\nPress enter to go back ")
		waitForEnter(c.Stdin)
	}
	return err
}

// waitForEnter reads byte by byte, so that nothing of what is typed after it is taken
func waitForEnter(r io.Reader) {
	b := make([]byte, 1)
	for r != nil {
		n, err := r.Read(b)
		if err != nil || (n == 1 && bytes.ContainsAny(b, "\r\n")) {
			return
		}
	}
}

func runInTerminal(cmd *exec.Cmd) tea.Cmd {
	c := &terminalCommand{Cmd: cmd}
	return tea.Exec(c, func(err error) tea.Msg { return sshMsg{err, c.quick} })
}

// ---- changes ----

func isPort(text string) error {
	if n, err := strconv.Atoi(text); err != nil || n < 1 || n > 65535 {
		return errors.New("must be a number from 1 to 65535")
	}
	return nil
}

func isName(text string) error {
	if text == placeholder {
		return errors.New("can't be used as a name")
	}
	return nil
}

func (m *model) newPassthrough(device Row) tea.Cmd {
	m.ask(form{title: "New passthrough for " + device.Title, fields: []formField{
		{name: "name", label: "Name", value: "ssh", needed: true, check: isName},
		{name: "host", label: "Host", value: "127.0.0.1", needed: true, check: isName},
		{name: "port", label: "Port", value: "22", needed: true, check: isPort},
	}, note: "Host and port are seen from the device. No password or key is stored.", done: func(f *form) tea.Cmd {
		name, host, port := f.value("name"), f.value("host"), f.value("port")
		return m.run(devicesList, Command{Do: []string{"remoteaccess", "configurations", "create-passthrough", "--device", device.ID,
			"--name", name, "--hostname", host, "--port", port}, Rows: []Row{device}, Sign: symAdd,
			Say: "Add the passthrough " + name + " to %s", Past: "Added the passthrough " + name + " to %s",
			Facts: [][2]string{{"Address", net.JoinHostPort(host, port)}}})
	}})
	return nil
}

func (m *model) deleteAccess(device Row, item Item) tea.Cmd {
	return m.run(devicesList, Command{Do: []string{"remoteaccess", "configurations", "delete", "--device", device.ID, "--id", item.ID},
		Rows: []Row{device}, Sign: symRemove, Say: "Delete the configuration " + item.Title + " of %s",
		Past: "Deleted the configuration " + item.Title + " of %s", Warn: "Nobody can connect with it any more. This can't be undone."})
}
