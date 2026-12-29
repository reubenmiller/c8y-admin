package main

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

const treeDoc = `{"id":"7","name":"Pump","c8y_Hardware":{"model":"PU-X2","serialNumber":"SN-480"},"my name":{"a.b":1.50},
"list":[{"name":"bash","url":"https://a","meta":{"url":"x"}},{"name":"curl","url":"https://b"}],"empty":{},"none":null,"big":12345678901234567}`

func shownPaths(filter string) string {
	root := newTree([]byte(treeDoc))
	terms := parseFilter(filter)
	root.filter(terms, !narrows(terms))
	var paths []string
	var walk func(n *node)
	walk = func(n *node) {
		for _, kid := range n.shownKids() {
			paths = append(paths, kid.path)
			walk(kid)
		}
	}
	walk(root)
	return strings.Join(paths, " ")
}

func TestTreeFilter(t *testing.T) {
	const hardware = ".c8y_Hardware .c8y_Hardware.model .c8y_Hardware.serialNumber"
	all := shownPaths("")
	for _, tc := range []struct{ filter, want string }{
		{"hardware", hardware},
		{"HARD", hardware},
		{"model", ".c8y_Hardware .c8y_Hardware.model"},
		{"hardware.model", ".c8y_Hardware .c8y_Hardware.model"},
		{"hardware -serial", ".c8y_Hardware .c8y_Hardware.model"},
		{"model,id", ".id .c8y_Hardware .c8y_Hardware.model"},
		{".name", ".name"},
		{"name -my* -.name -.list", ""},
		{"c8y_*", hardware},
		{"*ame", ".name .list .list[0] .list[0].name .list[1] .list[1].name .\"my name\" .\"my name\".\"a.b\""},
		{`."my name"."a.b"`, `."my name" ."my name"."a.b"`},
		{".list[1]", ".list .list[1] .list[1].name .list[1].url"},
		{".list[].url", ".list .list[0] .list[0].url .list[1] .list[1].url"},
		{"list -.list[].url -meta", ".list .list[0] .list[0].name .list[1] .list[1].name"},
		{"list -.list[0]", ".list .list[1] .list[1].name .list[1].url"},
		{"=sn-48", ".c8y_Hardware .c8y_Hardware.serialNumber"},
		{"=null", ".none"},
		{"nothing", ""},
		// words which are not finished
		{"-", all}, {"=", all}, {".", all}, {"  ,", all}, {`"`, ""},
	} {
		got := shownPaths(tc.filter)
		a, b := strings.Fields(got), strings.Fields(tc.want)
		slices.Sort(a)
		slices.Sort(b)
		if !slices.Equal(a, b) {
			t.Errorf("%q:\n got %s\nwant %s", tc.filter, got, tc.want)
		}
	}
	if got := shownPaths("-c8y_* -list -my*"); got != ".id .name .empty .none .big" {
		t.Error(got)
	}
}

// Every path which a key puts into the filter must find exactly this property
func TestPathsFindTheirProperty(t *testing.T) {
	var walk func(n *node)
	root := newTree([]byte(`{"a b":{"x,y":1,"q\"r":2,"":3,"é[0]":[[1,{"-z":4}]],"*":5,"=c":6,"Ü":7},"n":{"-":1,".":2}}`))
	var all []*node
	walk = func(n *node) {
		all = append(all, n)
		for _, kid := range n.kids {
			walk(kid)
		}
	}
	walk(root)
	for _, n := range all[1:] {
		terms := parseFilter(n.path + " -" + n.path)
		if len(terms) != 2 || !terms[1].hide {
			t.Errorf("%s: %v", n.path, terms)
			continue
		}
		for _, other := range all {
			if n.name != "*" && terms[0].matches(other) != (n == other) {
				t.Errorf("%s and %s", n.path, other.path)
			}
		}
	}
}

func openJSON(t *testing.T, doc string) (*model, *[]string) {
	t.Helper()
	b, m := startDevices(t, "dev")
	b.docs["101"] = doc
	copied := &[]string{}
	m.copyText = func(s string) tea.Cmd { *copied = append(*copied, s); return nil }
	m.hideOperations = true // space for the tree
	press(m, "v")
	return m, copied
}

func TestFoldTheTree(t *testing.T) {
	m, _ := openJSON(t, `{"id":"101","name":"Pump 1","hw":{"model":"X","deep":{"a":1}},"list":[{"n":"a"},{"n":"b"}],"self":"https://x","childDevices":{"references":[]}}`)
	wantText(t, m, "▾ hw: {2}", "  model: \"X\"", "▾ list: [2]", `▸ 0: {1}  n: "a"`, "2 built-in fields hidden")
	lacksText(t, m, "childDevices", "https://x", "properties")
	press(m, "b")
	wantText(t, m, "▸ childDevices: {1}", "https://x")
	lacksText(t, m, "built-in fields hidden")
	press(m, "down down enter")
	wantText(t, m, `▌▸ hw: {2}  model: "X", deep: {1}`)
	lacksText(t, m, "a: 1")
	press(m, "l l down l l") // open hw, go inside, to deep, inside
	wantText(t, m, "▌      a: 1")
	press(m, "h") // to the property around it
	wantText(t, m, "▌  ▾ deep: {1}")
	press(m, "h")
	wantText(t, m, "▌  ▸ deep: {1}")
	press(m, "z")
	wantText(t, m, "▌▸ hw: {2}", "▸ list: [2]", "▸ childDevices")
	press(m, "z")
	wantText(t, m, "▌▾ hw: {2}", "▾ deep", "▾ 0: {1}", "▾ childDevices", "references: []")
	// a click folds too
	clickOn(t, m, "list: [2]", 0)
	wantText(t, m, "▌▸ list: [2]")
}

func TestFilterKeys(t *testing.T) {
	m, copied := openJSON(t, `{"id":"101","name":"Pump 1","hw":{"model":"X","serial":"Y"},"list":[{"n":"a","url":"u1"},{"n":"b","url":"u2"}],"big":{"f":1}}`)
	press(m, "down down -")
	wantText(t, m, "/ -.hw", "9 of 12 properties", "▌▾ list: [2]")
	lacksText(t, m, "model")
	press(m, "down l down down") // the url of the first one
	press(m, "-")
	wantText(t, m, "-.list[].url", "▾ 0: {1 of 2}", "▸ 1: {1 of 2}")
	press(m, "backspace")
	wantText(t, m, "▾ 0: {2}", "/ -.hw")
	press(m, "backspace")
	wantText(t, m, "▾ hw: {2}")
	lacksText(t, m, "properties", "-.hw")

	// all keys are text while the filter is typed, also s, e, q, 1 and space
	press(m, "/ s e r space q 1")
	wantText(t, m, "/ ser q1▏", "▾ hw: {1 of 2}", `serial: "Y"`, "2 of 12 properties")
	lacksText(t, m, "model", "Shell command")
	press(m, "enter y")
	wantText(t, m, "▌▾ hw", "Copied the value of hw")
	press(m, "down y p +")
	if want := []string{"{\n  \"model\": \"X\",\n  \"serial\": \"Y\"\n}", "Y", "hw.serial"}; !slices.Equal(*copied, want) {
		t.Errorf("%q", *copied)
	}
	wantText(t, m, "/ .hw.serial", `▌    serial: "Y"`)
	press(m, "/ esc")
	wantText(t, m, "/ filter", "big: {1}")
	press(m, "/ x x enter")
	wantText(t, m, "Nothing matches the filter", "0 of 12")
	press(m, "enter - + y p z h l down")
	wantText(t, m, "Nothing matches the filter")
	m.Update(tea.PasteMsg{Content: "qqq"}) // not typing
	press(m, "backspace /")
	m.Update(tea.PasteMsg{Content: "hw.model"})
	wantText(t, m, "/ hw.model▏", `model: "X"`, "2 of 12")
	press(m, "esc")
	wantText(t, m, "─ Pump 1 ")
	press(m, "esc")
	wantText(t, m, "─ Devices")
}

func TestFilterStaysForTheNextDevice(t *testing.T) {
	_, m := startDevices(t, "dev")
	press(m, "v / s e r i a l enter")
	wantText(t, m, `serialNumber: "SN-0"`)
	press(m, "esc down v")
	wantText(t, m, "─ Pump 2", "/ serial", `serialNumber: "SN-1"`, "2 of ")
	press(m, "esc tab v") // another kind has its own
	wantText(t, m, "/ filter", `name: "Berlin"`)
}

// Without the JSON, the text must not be read as keys for a shell command or an edit
func TestFilterCanBeTypedWhileItLoads(t *testing.T) {
	_, m := startDevices(t, "dev")
	key := detailKey{devicesList, "101"}
	delete(m.details, key)
	m.Update(keyMsg("v")) // the answer is not there yet
	press(m, "/ s e")
	wantText(t, m, "Loading", "/ se▏")
	if m.popup != noPopup {
		t.Error("a dialog is open")
	}
	drain(m, func() tea.Msg { return detailMsg{key: key, doc: []byte(sampleDocs()["101"])} })
	wantText(t, m, `serialNumber: "SN-0"`)
}

func TestReloadKeepsTheCursorAndTheFolds(t *testing.T) {
	m, _ := openJSON(t, `{"id":"101","hw":{"a":1},"x":{"b":2},"last":3}`)
	press(m, "down enter down down")
	wantText(t, m, "▌    b: 2")
	m.backend.(*fakeBackend).docs["101"] = `{"id":"101","new":1,"hw":{"a":1},"x":{"b":5},"last":3}`
	press(m, "r")
	wantText(t, m, "▌    b: 5", "▸ hw", "new: 1")
}

func TestLongTextInTheTree(t *testing.T) {
	m, _ := openJSON(t, `{"id":"101","text":"`+strings.Repeat("word ", 60)+`end","lines":"one\ntwo\u001b[2J","`+strings.Repeat("n", 300)+`":1}`)
	wantText(t, m, `▸ text: "word word`, "…", `▸ lines: "one\ntwo\u001b[2J"`)
	press(m, "down l")
	wantText(t, m, "▾ text:", "word end")
	press(m, "end up l")
	wantText(t, m, "▌▾ lines", "│     one", "│     two")
	press(m, "down down h")
	wantText(t, m, "▌▸ lines")
}

func TestNotJSON(t *testing.T) {
	for _, doc := range []string{"", "nope", "[]", "{}", `"x"`, "[1]", `{"a":1,"a":2}`, `{"a"`, "null"} {
		m, _ := openJSON(t, doc)
		press(m, "enter z - + y p h l end /")
		press(m, "a enter")
		_ = m.View()
	}
}

// A long output is above the JSON of an operation
func TestTreeOfAnOperation(t *testing.T) {
	b, m := startDevices(t, "dev")
	b.activity.Operations = []Item{{ID: "2", Title: "$ ls", Status: "SUCCESSFUL",
		Doc: []byte(`{"id":"2","status":"SUCCESSFUL","c8y_Command":{"text":"ls","result":"` + strings.Repeat(`line\n`, 40) + `the end"}}`)}}
	press(m, "enter 3 enter")
	wantText(t, m, "Output", "/ filter", "    line")
	press(m, "end")
	wantText(t, m, "the end", "c8y_Command: {2}", `▌  ▸ result`)
	press(m, "/ s t a enter")
	wantText(t, m, "/ sta", "1 of 5 properties")
	press(m, "end")
	wantText(t, m, `▌  status: "SUCCESSFUL"`)
	press(m, "esc")
	wantText(t, m, "Operations 1")
	press(m, "enter end")
	wantText(t, m, "/ sta", `▌  status: "SUCCESSFUL"`)
}

// The JSON is one of the sections, so the keys to leave it are the same as in the others
func TestLeaveTheJSON(t *testing.T) {
	m, _ := openJSON(t, `{"id":"101","name":"Pump 1","hw":{"model":"X"}}`)
	wantText(t, m, "/ filter", "tab next section", "b built-in fields")
	for _, keys := range []string{"left", "tab", "right", "/ tab", "/ x tab", "3", "/ enter left"} {
		m.goTo(jsonSection)
		press(m, keys)
		if m.open.section == jsonSection || m.open.json.typing {
			t.Errorf("%q: section %d, typing %v", keys, m.open.section, m.open.json.typing)
		}
	}
	// a click on another section also ends the typing
	press(m, "v /")
	clickOn(t, m, "Overview", 1)
	press(m, "v")
	if m.open.json.typing {
		t.Error("the filter has the focus")
	}
}

func TestBuiltInFields(t *testing.T) {
	const links = `"self":"https://x/101","childDevices":{"references":[{"managedObject":{"name":"Child"}}]},"additionParents":{"references":[]}`
	m, _ := openJSON(t, `{"id":"101","name":"Pump 1","source":{"id":"5","self":"https://x/5"},"mine":{"childDevices":7},`+links+`}`)
	wantText(t, m, "4 built-in fields hidden", "source: {1}", "childDevices: 7")
	lacksText(t, m, "https", "references", "additionParents")
	// the filter can still ask for them, but a common word does not find what is inside
	press(m, "/ a d d i t i o n enter")
	wantText(t, m, "additionParents: {1}", "3 built-in fields hidden")
	press(m, "/ esc / n a m e enter")
	wantText(t, m, `name: "Pump 1"`)
	lacksText(t, m, "Child")
	press(m, "/ esc b")
	wantText(t, m, "additionParents: {1}", "source: {2}", "https://x/5")
	// it is the same for the next device
	press(m, "esc down v")
	if m.shownTree().skipped != 0 {
		t.Error("hidden again")
	}
	press(m, "esc up v b")
	clickOn(t, m, "hidden", 0)
	if !m.builtIn {
		t.Error("a click does not show them")
	}
}

func BenchmarkTree(b *testing.B) {
	doc := []byte(`{"list":[` + strings.TrimSuffix(strings.Repeat(`{"name":"bash","version":"1.0","url":"https://example.com"},`, 5000), ",") + `]}`)
	v, state := &tree{}, &treeState{plain: folds{all: 'u'}}
	root := newTree(doc)
	for b.Loop() {
		state.version++
		state.filter = "version -url"
		v.lay(root, state, nil, 120)
	}
}
