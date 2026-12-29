package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/tidwall/gjson"
)

// attached is the file of an event or of the repository
type attached struct {
	name, kind string
	size       int64
}

// eventFile returns the file of an event. Cumulocity describes it in c8y_IsBinary, other servers
// next to it
func eventFile(doc gjson.Result) (attached, bool) {
	if !doc.Get("c8y_IsBinary").Exists() {
		return attached{}, false
	}
	at := doc.Get("c8y_IsBinary")
	if !at.Get("name").Exists() {
		at = doc
	}
	kind := text(at, "type")
	if at.Get("contentType").Exists() {
		kind = text(at, "contentType")
	}
	if kind, _, _ = strings.Cut(kind, ";"); strings.HasPrefix(kind, "multipart/") {
		kind = "" // that is how it was sent, not what it is
	}
	return attached{name: text(at, "name"), kind: kind, size: at.Get("length").Int()}, true
}

func hasFile(row Row) bool { return gjson.GetBytes(row.Doc, "c8y_IsBinary").Exists() }

// title is the name of a file, also if it has none
func (a attached) title() string {
	if a.name == "" {
		return "file"
	}
	return a.name
}

// localName is only the last part of the name, as the name of a file can be any path
func localName(name string) string {
	name = clean(name)
	name = name[strings.LastIndexAny(name, `/\`)+1:]
	name = strings.NewReplacer("{", "_", "}", "_").Replace(name) // c8y would replace these
	if strings.Trim(name, "_. ") == "" {
		return "file"
	}
	return fileName(name)
}

// ---- show ----

// showFile reads a file and shows its text. f has what the popup says about it
func (m *model) showFile(f file, size int64, read func() ([]byte, error)) tea.Cmd {
	if size > fileLimit {
		return m.notify(noticeInfo, fmt.Sprintf("%s is %s, too large to show. Press w to save it", f.item.Title, fileSize(size)))
	}
	m.preparing = "Reading " + f.item.Title
	return func() tea.Msg {
		data, err := read()
		f.text = data
		return fileMsg{file: f, err: err}
	}
}

func (m *model) showEventFile(row Row) tea.Cmd {
	a, _ := eventFile(gjson.ParseBytes(row.Doc))
	id, backend := row.ID, m.backend
	f := file{item: Item{Title: a.title()}, of: "of the event " + row.Title, name: localName(a.name), mime: a.kind}
	return m.showFile(f, a.size, func() ([]byte, error) { return backend.File(id) })
}

func (m *model) showBinary(row Row) tea.Cmd {
	doc := gjson.ParseBytes(row.Doc)
	id, backend := row.ID, m.backend
	f := file{item: Item{Title: row.Title}, of: "of the repository", name: localName(text(doc, "name")), mime: text(doc, "contentType")}
	return m.showFile(f, doc.Get("length").Int(), func() ([]byte, error) { return backend.Binary(id) })
}

// notText says what can be done with a file which can't be shown
func (m *model) notText(f file) tea.Cmd {
	about := fileSize(int64(len(f.text)))
	if f.mime != "" {
		about = f.mime + ", " + about
	}
	return m.notify(noticeInfo, fmt.Sprintf("%s is not a text (%s). Press w to save it", f.item.Title, about))
}

// ---- save ----

// newPath is a check for the path of a file which does not exist yet
func newPath(path string) error {
	path = homePath(path)
	if strings.ContainsAny(path, "{}") {
		return errors.New("{ and } can't be used") // c8y replaces them
	}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		return errors.New("there is a file or folder with this name already")
	}
	if info, err := os.Stat(filepath.Dir(path)); err != nil || !info.IsDir() {
		return errors.New("the folder does not exist")
	}
	return nil
}

// saveAs asks where to keep a file on this computer, and lets write do it
func (m *model) saveAs(title, name string, write func(path string) tea.Cmd) tea.Cmd {
	m.ask(form{title: title, button: "Save", fields: []formField{{name: "path", label: "Save as", value: name, needed: true, check: newPath}},
		note: "A name without a folder is in the current folder.", done: func(f *form) tea.Cmd {
			path := homePath(f.value("path"))
			if full, err := filepath.Abs(path); err == nil {
				path = full
			}
			return write(path)
		}})
	return nil
}

// reserve creates the file, which only this user can read. It fails if there is one already, so
// nothing is overwritten
func reserve(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}

// writeFile saves data which was read already
func (m *model) writeFile(path string, data []byte) tea.Cmd {
	out, err := reserve(path)
	if err == nil {
		_, err = out.Write(data)
		err = errors.Join(err, out.Close())
		if err != nil {
			_ = os.Remove(path)
		}
	}
	if err != nil {
		return m.notify(noticeError, "Could not save: "+err.Error())
	}
	return m.notify(noticeGood, fmt.Sprintf("Saved %s to %s", fileSize(int64(len(data))), path))
}

// reportMsg is the end of a command which changes nothing in the tenant
type reportMsg struct {
	done, failed string
	err          error
}

func (m *model) reported(msg reportMsg) tea.Cmd {
	if msg.err != nil {
		return m.notify(noticeError, msg.failed+": "+msg.err.Error())
	}
	return m.notify(noticeGood, msg.done)
}

// runAndReport runs a c8y command in the background, without a dialog, as it changes nothing
func (m *model) runAndReport(busy, done, failed string, args []string, onError func()) tea.Cmd {
	backend := m.backend
	m.notify(noticeInfo, busy)
	return func() tea.Msg {
		_, err := backend.Run(args, "")
		if err != nil && onError != nil {
			onError()
		}
		return reportMsg{done, failed, err}
	}
}

// download saves a file with c8y, which has no limit for its size. args name the file
func (m *model) download(path string, args ...string) tea.Cmd {
	if m.session.Dry {
		return m.notify(noticeGood, "Dry run, nothing was saved")
	}
	// c8y writes into the file which is there, so it keeps its permissions
	out, err := reserve(path)
	if err == nil {
		err = out.Close()
	}
	if err != nil {
		return m.notify(noticeError, "Could not save: "+err.Error())
	}
	return m.runAndReport("Saving to "+path, "Saved to "+path, "Could not save", append(args, "--outputFileRaw", path),
		func() { _ = os.Remove(path) })
}

// ---- actions ----

var fileActions = []action{
	{key: "p", label: "Show file", kind: forOne, reads: true, when: hasFile, why: "has no file", offered: true,
		do: func(m *model, rows []Row) tea.Cmd { return m.showEventFile(rows[0]) }},
	{key: "w", label: "Save file", kind: forOne, reads: true, when: hasFile, why: "has no file", offered: true,
		do: func(m *model, rows []Row) tea.Cmd {
			a, _ := eventFile(gjson.ParseBytes(rows[0].Doc))
			id := rows[0].ID
			return m.saveAs("Save "+a.title(), localName(a.name), func(path string) tea.Cmd {
				return m.download(path, "events", "downloadBinary", "--id", id)
			})
		}},
	{label: "Attach a file", kind: forOne, quiet: true, when: not(hasFile), why: "has a file already", do: attachFile},
}

var binaryActions = []action{
	{key: "p", label: "Show file", kind: forOne, reads: true, do: func(m *model, rows []Row) tea.Cmd { return m.showBinary(rows[0]) }},
	{key: "w", label: "Save file", kind: forOne, reads: true, do: func(m *model, rows []Row) tea.Cmd {
		id, name := rows[0].ID, localName(gjson.GetBytes(rows[0].Doc, "name").String())
		return m.saveAs("Save "+rows[0].Title, name, func(path string) tea.Cmd { return m.download(path, "binaries", "get", "--id", id) })
	}},
}

func attachFile(m *model, rows []Row) tea.Cmd {
	row := rows[0]
	m.ask(form{title: "Attach a file to " + row.Title, fields: []formField{{name: "file", label: "File", needed: true, hint: "path on this computer", check: isFile}},
		done: func(f *form) tea.Cmd {
			path := homePath(f.value("file"))
			c := Command{Do: []string{"events", "createBinary", "--id", placeholder, "--file", path}, Rows: rows, Sign: symAdd,
				Say: "Attach " + filepath.Base(path) + " to %s", Past: "Attached " + filepath.Base(path) + " to %s",
				Note: "Everyone who can read the event can download the file."}
			m.complete(eventsList, &c)
			m.confirm(&job{list: eventsList, commands: []Command{c}, then: func(*job) tea.Cmd {
				m.outdated(devicesList, row.Source) // its page shows the events too
				return nil
			}})
			return nil
		}})
	return nil
}
