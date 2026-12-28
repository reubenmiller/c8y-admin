package main

import (
	"math/rand/v2"
	"strings"
	"testing"
)

func part(doc, filter string) *node {
	root, conditions := newTree([]byte(doc)), parseFilter(filter)
	root.filter(conditions, !narrows(conditions))
	return root
}

func TestMergeKeepsWhatIsHidden(t *testing.T) {
	const doc = `{"name":"P","hw":{"model":"X","serial":"1","deep":{"a":1.50,"b":12345678901234567}},` +
		`"list":[{"n":"a","url":"u1"},{"n":"b","url":"u2"}],"tags":["x","y"]}`
	for _, tc := range []struct{ filter, shown, edited, want string }{
		{"serial", `{"hw":{"serial":"1"}}`, `{"hw":{"serial":"2"}}`, strings.Replace(doc, `"1"`, `"2"`, 1)},
		// new properties are added
		{"serial", `{"hw":{"serial":"1"}}`, `{"hw":{"serial":"1","new":true},"top":1}`,
			strings.Replace(strings.Replace(doc, `67}}`, `67},"new":true}`, 1), `["x","y"]`, `["x","y"],"top":1`, 1)},
		// only what was shown is removed
		{"serial", `{"hw":{"serial":"1"}}`, `{"hw":{}}`, strings.Replace(doc, `"serial":"1",`, "", 1)},
		{"serial", `{"hw":{"serial":"1"}}`, `{}`, strings.Replace(doc, `"serial":"1",`, "", 1)},
		{"tags .hw.deep.a", `{"hw":{"deep":{"a":1.50}},"tags":["x","y"]}`, `{"hw":{"deep":{"a":2}},"tags":["y"]}`,
			strings.Replace(strings.Replace(doc, `1.50`, `2`, 1), `["x","y"]`, `["y"]`, 1)},
		{"list -url", `{"list":[{"n":"a"},{"n":"b"}]}`, `{"list":[{"n":"a"},{"n":"c"}]}`, strings.Replace(doc, `"b","url"`, `"c","url"`, 1)},
		{".list[1]", `{"list":[{"n":"b","url":"u2"}]}`, `{"list":[{"n":"c","url":"u3"}]}`,
			strings.Replace(doc, `{"n":"b","url":"u2"}`, `{"n":"c","url":"u3"}`, 1)},
		{"-hw -list", `{"name":"P","tags":["x","y"]}`, `{"name":"Q"}`, strings.Replace(strings.Replace(doc, `"P"`, `"Q"`, 1), `,"tags":["x","y"]`, "", 1)},
		{"", doc, `{"a":1}`, `{"a":1}`},

		// these could lose something
		{"serial", "", `{"hw":null}`, "error: hw has hidden properties, so it can't be replaced"},
		{"serial", "", `{"hw":{"serial":"1","model":"Y"}}`, "error: hw.model is there already, but the filter hides it"},
		{"serial", "", `{"hw":{"serial":"1"},"name":"Y"}`, "error: name is there already, but the filter hides it"},
		{"list -url", "", `{"list":[{"n":"b"}]}`, "error: list has hidden properties, so entries can't be added or removed"},
		{"list -url", "", `{"list":[{"n":"b"},{"n":"a"}]}`, "error: list has hidden properties, so its entries can't change places"},
		{"list -url", "", `{}`, "error: list has hidden properties, so it can't be removed"},
		{"serial", "", `[]`, "error: the text must be a JSON object: { ... }"},
	} {
		root := part(doc, tc.filter)
		if got := string(root.shownJSON()); tc.shown != "" && got != tc.shown {
			t.Errorf("%q shows %s", tc.filter, got)
		}
		got, err := root.merge([]byte(tc.edited))
		if err != nil {
			got = []byte("error: " + err.Error())
		}
		if string(got) != tc.want {
			t.Errorf("%q %s:\n got %s\nwant %s", tc.filter, tc.edited, got, tc.want)
		}
	}
}

// Whatever the filter is, a text which is not changed gives the same document
func TestMergeWithoutAChange(t *testing.T) {
	docs := []string{treeDoc, sampleDocs()["101"], `{"a":[[1,2],[{"b":[]},{}],null],"c":{"a":{"b":{"c":[1]}}}}`, `{"a":[{"x":1},{"x":1},{"x":1,"b":2}]}`}
	words := []string{"a", "b", "c", "x", "name", "url", "list", "serial", "=1", "=null", "c8y_*", ".a[0]", ".a[].b", ".list[].url", ".c.a", "hardware"}
	for range 3000 {
		doc := docs[rand.IntN(len(docs))]
		filter := ""
		for range 1 + rand.IntN(4) {
			filter += []string{" ", " -"}[rand.IntN(2)] + words[rand.IntN(len(words))]
		}
		root := part(doc, filter)
		got, err := root.merge(pretty(root.shownJSON()))
		if err != nil || !sameJSON([]byte(doc), got) {
			t.Fatalf("%q: %v\n got %s\nwant %s", filter, err, got, doc)
		}
	}
}

func TestEditOnlyWhatIsShown(t *testing.T) {
	b, m := startDevices(t, "dev")
	b.docs["101"] = strings.Replace(b.docs["101"], `"serialNumber":"SN-0"`, `"model":"X","serialNumber":"SN-0"`, 1)
	seen := editor(m, replace("SN-0", "SN-9"))
	press(m, "v / s e r i a l enter e")
	if want := "{\n  \"c8y_Hardware\": {\n    \"serialNumber\": \"SN-0\"\n  }\n}\n"; (*seen)[0] != want {
		t.Error((*seen)[0])
	}
	wantText(t, m, "Change the JSON of Pump 1?", `+   "serialNumber": "SN-9"`, `"model": "X"`)
	press(m, "y")
	wantRan(t, b, `inventory update --id 101 --data {"c8y_Hardware":{"model":"X","serialNumber":"SN-9"}} --force`)
	wantText(t, m, "/ serial", `serialNumber: "SN-9"`, "e edit shown", "E edit all")
	press(m, "u y")
	if !strings.Contains(b.docs["101"], `"model":"X"`) || !strings.Contains(b.docs["101"], "SN-0") {
		t.Error(b.docs["101"])
	}

	// what can't be merged is not lost, and nothing is sent
	b.ran = nil
	editor(m, replace(`"serialNumber": "SN-0"`, `"model": "Y"`))
	press(m, "e")
	wantText(t, m, "This text can't be used", "c8y_Hardware.model is there already, but the filter hides it")
	seen = editor(m, replace(`"model": "Y"`, `"serialNumber": "SN-5"`))
	press(m, "e")
	if !strings.Contains((*seen)[0], `"model": "Y"`) {
		t.Error((*seen)[0])
	}
	wantText(t, m, `+   "serialNumber": "SN-5"`)
	press(m, "esc")
	wantRan(t, b)

	// E is the whole JSON, and a list ignores the filter of the JSON
	seen = editor(m, func(s string) string { return s })
	press(m, "E esc e")
	for i, text := range *seen {
		if !strings.Contains(text, `"name": "Pump 1"`) || !strings.Contains(text, "limits") {
			t.Error(i, text)
		}
	}
	// the server sets this one
	press(m, "v / esc / A v a i l enter e")
	wantText(t, m, "The filter shows nothing which can be changed")
	if len(*seen) != 2 {
		t.Error(*seen)
	}
}
