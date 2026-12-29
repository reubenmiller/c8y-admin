package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// longPart is the number of values from which a part of the JSON starts folded
const longPart = 40

// node is one value of a JSON document
type node struct {
	name   string // empty for the root and in arrays
	raw    json.RawMessage
	kind   byte   // the first character: { [ " n t f, or a number
	text   string // of a single value, for the screen
	kids   []*node
	parent *node
	// path is the one of jq: .a.b[3].c. In anyPath the indexes are left out: .a.b[].c
	path, anyPath string
	// sel is the path for --select: a.b.3.c
	sel  string
	size int // number of values inside

	// set by the filter
	shown bool
	hit   bool // matches by itself
	skip  bool // a built-in field which is hidden
	inner bool // is only shown because of something inside
}

func (n *node) container() bool { return n.kind == '{' || n.kind == '[' }

// newTree reads a document. What is not valid JSON becomes one text
func newTree(doc []byte) *node {
	root := &node{raw: doc, path: ".", anyPath: "."}
	root.read()
	return root
}

func (n *node) read() {
	n.raw = json.RawMessage(strings.TrimSpace(string(n.raw)))
	if len(n.raw) == 0 {
		return
	}
	n.kind = n.raw[0]
	add := func(kid *node) {
		kid.parent = n
		kid.read()
		n.size += 1 + kid.size
		n.kids = append(n.kids, kid)
	}
	base, anyBase := strings.TrimSuffix(n.path, "."), strings.TrimSuffix(n.anyPath, ".")
	join := func(part string) string { return strings.TrimPrefix(n.sel+"."+part, ".") }
	switch n.kind {
	case '{':
		all, err := fields(n.raw)
		if err != nil {
			n.kind, n.text = '"', clean(string(n.raw))
			return
		}
		for _, f := range all {
			part := "." + pathName(f.name)
			add(&node{name: f.name, raw: f.value, path: base + part, anyPath: anyBase + part, sel: join(f.name)})
		}
	case '[':
		var all []json.RawMessage
		if err := json.Unmarshal(n.raw, &all); err != nil {
			n.kind, n.text = '"', clean(string(n.raw))
			return
		}
		for i, value := range all {
			add(&node{raw: value, path: fmt.Sprintf("%s[%d]", n.path, i), anyPath: n.anyPath + "[]", sel: join(strconv.Itoa(i))})
		}
	case '"':
		n.text = clean(string(marshal(n.value())))
	default:
		n.text = clean(string(n.raw)) // as it was written, so large numbers stay exact
	}
}

// pathName has quotes if the name could not be read in a filter otherwise
func pathName(name string) string {
	if name == "" || strings.ContainsAny(name, " \t\r\n.,\"[]*") {
		return string(marshal(name))
	}
	return name
}

// value is the text of a string, or the JSON of anything else
func (n *node) value() string {
	var text string
	if n.kind == '"' && json.Unmarshal(n.raw, &text) == nil {
		return text
	}
	return string(pretty(n.raw))
}

// label is the name, or the number in an array
func (n *node) label() string {
	if n.parent != nil && n.parent.kind == '[' {
		return n.sel[strings.LastIndex(n.sel, ".")+1:]
	}
	return clean(n.name)
}

func (n *node) link() bool { return n.parent != nil && n.parent.parent == nil && isLink(n.name) }

// builtIn is true for the links to other objects, which the server adds. They are long and rarely
// needed
func (n *node) builtIn() bool { return n.link() || (n.name == "self" && n.kind == '"') }

// skipBuiltIn hides these fields, but not the ones which the filter asks for by their name. It
// returns how many are hidden
func (n *node) skipBuiltIn(hide bool, terms []condition) int {
	count := 0
	for _, kid := range n.kids {
		name := strings.ToLower(kid.name)
		kid.skip = hide && kid.builtIn() && !slices.ContainsFunc(terms, func(t condition) bool {
			return !t.hide && t.kind != '=' && (t.matches(kid) || strings.Contains(t.text, name))
		})
		if kid.skip {
			count++
			continue
		}
		count += kid.skipBuiltIn(hide, terms)
	}
	return count
}

// ---- filter ----

// condition is one word of a filter:
//
//	serial             properties with this in the name
//	c8y_*              the whole name, with wildcards
//	.c8y_Hardware.name exactly this property
//	=SN-48             properties with this in the value
//
// With a minus before it, the properties are hidden
type condition struct {
	hide bool
	kind byte // '.', '=' or 0 for a name
	text string
}

// filterWords splits at spaces and commas which are not in quotes
func filterWords(filter string) []string {
	quoted, escaped := false, false
	return strings.FieldsFunc(filter, func(r rune) bool {
		if r == '"' && !escaped {
			quoted = !quoted
		}
		escaped = quoted && r == '\\' && !escaped
		return !quoted && (r == ' ' || r == ',')
	})
}

func parseFilter(filter string) []condition {
	var terms []condition
	for _, word := range filterWords(filter) {
		t := condition{}
		word, t.hide = strings.CutPrefix(strings.ToLower(word), "-")
		if word != "" && (word[0] == '.' || word[0] == '=') {
			t.kind = word[0]
		}
		if t.kind == '=' {
			word = strings.Trim(word[1:], `"`)
		}
		// a word which is not finished matches nothing
		if t.text = word; word != "" && word != "." {
			terms = append(terms, t)
		}
	}
	return terms
}

func (t condition) matches(n *node) bool {
	if n.parent == nil && len(n.kids) > 0 {
		return false
	}
	path, anyPath := strings.ToLower(n.path), strings.ToLower(n.anyPath)
	switch {
	case t.kind == '=':
		return !n.container() && strings.Contains(strings.ToLower(n.text), t.text)
	case t.kind == '.':
		return glob(t.text, path) || glob(t.text, anyPath)
	case n.name == "":
		return false
	case strings.Contains(t.text, "*"):
		return glob(t.text, strings.ToLower(n.name))
	case strings.Contains(t.text, "."):
		return strings.Contains(anyPath, t.text) || strings.Contains(path, t.text)
	}
	return strings.Contains(strings.ToLower(n.name), t.text)
}

// glob compares the whole text. Only * is special
func glob(pattern, text string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == text
	}
	rest, ok := strings.CutPrefix(text, parts[0])
	if !ok {
		return false
	}
	for _, part := range parts[1 : len(parts)-1] {
		i := strings.Index(rest, part)
		if i < 0 {
			return false
		}
		rest = rest[i+len(part):]
	}
	return strings.HasSuffix(rest, parts[len(parts)-1])
}

func narrows(terms []condition) bool {
	return slices.ContainsFunc(terms, func(t condition) bool { return !t.hide })
}

// filter decides what is shown. A property which matches is shown with all it has, except for
// what is hidden. The ones around it are shown too, as they tell where it is
func (n *node) filter(terms []condition, all bool) bool {
	n.shown, n.hit, n.inner = false, false, false
	if n.skip {
		n.hideAll()
		return false
	}
	for _, t := range terms {
		if !t.matches(n) {
			continue
		}
		if t.hide {
			n.hideAll()
			return false
		}
		n.hit = true
	}
	all = all || n.hit
	inside := false
	for _, kid := range n.kids {
		inside = kid.filter(terms, all) || inside
	}
	n.shown, n.inner = all || inside, inside && !all
	return n.shown
}

func (n *node) hideAll() {
	n.shown, n.hit, n.inner = false, false, false
	for _, kid := range n.kids {
		kid.hideAll()
	}
}

// count returns the number of properties, and how many of them the filter shows. Hidden built-in
// fields are not counted
func (n *node) count() (shown, all int) {
	if n.skip {
		return 0, 0
	}
	if n.name != "" {
		all++
		if n.shown {
			shown++
		}
	}
	for _, kid := range n.kids {
		s, a := kid.count()
		shown, all = shown+s, all+a
	}
	return shown, all
}

func (n *node) shownKids() []*node {
	var kids []*node
	for _, kid := range n.kids {
		if kid.shown {
			kids = append(kids, kid)
		}
	}
	return kids
}

// amount is the number of values in a container, e.g. {3}, or {1 of 3} with a filter
func (n *node) amount() string {
	all := 0
	for _, kid := range n.kids {
		if !kid.skip {
			all++
		}
	}
	text := strconv.Itoa(all)
	if shown := len(n.shownKids()); shown != all {
		text = fmt.Sprintf("%d of %d", shown, all)
	}
	if n.kind == '[' {
		return "[" + text + "]"
	}
	return "{" + text + "}"
}

// preview is what a folded container has inside
func (n *node) preview(width int) string {
	var out strings.Builder
	for i, kid := range n.shownKids() {
		if i > 0 {
			out.WriteString(", ")
		}
		if n.kind == '{' {
			out.WriteString(kid.label() + ": ")
		}
		switch {
		case len(kid.kids) > 0:
			out.WriteString(kid.amount())
		default:
			out.WriteString(ansi.Truncate(kid.single(), 40, "…"))
		}
		if out.Len() > 4*width {
			break
		}
	}
	return ansi.Truncate(out.String(), max(0, width), "…")
}

// single is a value without anything inside
func (n *node) single() string {
	switch n.kind {
	case '{':
		return "{}"
	case '[':
		return "[]"
	}
	return n.text
}

// ---- lines ----

// folds is what the user folded and unfolded. The paths are the same for the next device
type folds struct {
	all   byte // 'f' for all folded, 'u' for all unfolded, or 0
	paths map[string]bool
}

// treeState is kept while other rows are opened, so they can be compared
type treeState struct {
	filter string
	// a filter opens what it finds, without a change of the folds from before
	plain, filtered folds
	builtIn         bool // also show the built-in fields
	version         int
}

func (s *treeState) folds() *folds {
	if narrows(parseFilter(s.filter)) {
		return &s.filtered
	}
	return &s.plain
}

func (s *treeState) setFilter(filter string) {
	if filter != s.filter {
		s.filter, s.filtered = filter, folds{}
		s.version++
	}
}

func (s *treeState) fold(n *node, folded bool) {
	f := s.folds()
	if f.paths == nil {
		f.paths = map[string]bool{}
	}
	f.paths[n.path] = folded
	s.version++
}

func (f *folds) folded(n *node) bool {
	if folded, ok := f.paths[n.path]; ok {
		return folded
	}
	switch {
	case !n.container():
		return true
	case f.all != 0:
		return f.all == 'f'
	case n.hit || n.inner:
		return false
	}
	return n.link() || n.size > longPart || n.parent.kind == '['
}

type treeLine struct {
	n    *node // nil for a text above the JSON
	part int   // more than 0 for the lines of a long text
	text string
}

// tree shows a document. The cursor is on a line
type tree struct {
	state          *treeState
	root           *node
	head           []string
	lines          []treeLine
	cursor, offset int
	typing         bool // the filter has the focus
	most           int  // the most lines there were
	skipped        int  // the number of hidden built-in fields
	drawn          layout
}

// layout is all that decides about the lines
type layout struct {
	root                 *node
	state                *treeState
	version, head, width int
}

// lay makes the lines again if something changed, and keeps the cursor where it was
func (v *tree) lay(root *node, state *treeState, head []string, width int) {
	v.root, v.state, v.head = root, state, head
	now := layout{root, state, state.version, len(head), width}
	if now == v.drawn {
		return
	}
	v.drawn = now
	at := v.at()
	terms := parseFilter(state.filter)
	v.skipped = root.skipBuiltIn(!state.builtIn, terms)
	root.filter(terms, !narrows(terms))
	v.lines = nil
	for _, text := range head {
		v.lines = append(v.lines, treeLine{text: text})
	}
	if len(root.kids) == 0 && root.kind != 0 {
		v.add(root, state.folds(), width)
	}
	for _, kid := range root.kids {
		v.add(kid, state.folds(), width)
	}
	v.most = max(v.most, len(v.lines))
	if at.n != nil {
		v.moveTo(at.n.path, at.part)
	}
	v.move(0)
}

func (v *tree) add(n *node, f *folds, width int) {
	if !n.shown {
		return
	}
	v.lines = append(v.lines, treeLine{n: n})
	if !v.canFold(n, width) || f.folded(n) {
		return
	}
	if !n.container() {
		for i, text := range textLines(n.value(), width-2*n.depth()-6) {
			v.lines = append(v.lines, treeLine{n, i + 1, text})
		}
		return
	}
	for _, kid := range n.kids {
		v.add(kid, f, width)
	}
}

// depth is 0 for the properties of the root
func (n *node) depth() int {
	depth := -1
	for p := n.parent; p != nil; p = p.parent {
		depth++
	}
	return max(0, depth)
}

// room is the width for the value on the line of its name
func (n *node) room(width int) int {
	return max(1, width-2*n.depth()-3-ansi.StringWidth(n.label())-2-1)
}

// canFold is also true for a text which is too long for its line
func (v *tree) canFold(n *node, width int) bool {
	if n.container() {
		return len(n.kids) > 0
	}
	return n.kind == '"' && (ansi.StringWidth(n.text) > n.room(width) || strings.Contains(n.value(), "\n"))
}

func (v *tree) isFolded(n *node) bool { return v.state.folds().folded(n) }

func (v *tree) at() treeLine {
	if v.cursor < len(v.lines) {
		return v.lines[v.cursor]
	}
	return treeLine{}
}

// moveTo goes to a property if it is there
func (v *tree) moveTo(path string, part int) {
	for i, line := range v.lines {
		if line.n != nil && line.n.path == path && line.part <= part {
			v.cursor = i
		}
	}
}

func (v *tree) move(by int) { v.cursor = max(0, min(v.cursor+by, len(v.lines)-1)) }

// show returns the first visible line. The screen only moves if the cursor leaves it
func (v *tree) show(rows int) int {
	v.offset = max(v.cursor-rows+1, min(v.offset, v.cursor))
	v.offset = max(0, min(v.offset, len(v.lines)-rows))
	return v.offset
}

func (v *tree) toggle() {
	if n := v.at().n; n != nil && v.canFold(n, v.drawn.width) {
		v.state.fold(n, !v.isFolded(n))
		if v.at().part > 0 {
			v.moveTo(n.path, 0)
		}
	}
}

// open goes one step to the right in the tree
func (v *tree) open() {
	n := v.at().n
	switch {
	case n == nil:
	case v.canFold(n, v.drawn.width) && v.isFolded(n):
		v.state.fold(n, false)
	case n.container() && len(n.kids) > 0:
		v.move(1)
	}
}

// shut folds the property, or goes to the one around it
func (v *tree) shut() {
	n := v.at().n
	switch {
	case n == nil:
	case v.canFold(n, v.drawn.width) && !v.isFolded(n):
		v.state.fold(n, true)
		v.moveTo(n.path, 0)
	case n.parent != nil:
		v.moveTo(n.parent.path, 0)
	}
}

// foldAll folds everything, or unfolds it if nothing is open
func (v *tree) foldAll() {
	f, all := v.state.folds(), byte('u')
	if slices.ContainsFunc(v.lines, func(l treeLine) bool {
		return l.n != nil && l.n.container() && len(l.n.kids) > 0 && !f.folded(l.n)
	}) {
		all = 'f'
		if n := v.at().n; n != nil {
			for n.parent != nil && n.parent.parent != nil {
				n = n.parent
			}
			v.moveTo(n.path, 0)
		}
	}
	*f = folds{all: all}
	v.state.version++
}

// hide adds the property at the cursor to the filter. In an array it is hidden in all of its parts
func (v *tree) hide() {
	if n := v.at().n; n != nil && n.parent != nil {
		path := n.path
		if n.name != "" {
			path = n.anyPath
		}
		v.state.setFilter(strings.TrimSpace(v.state.filter + " -" + path))
		v.lines[v.cursor] = treeLine{} // stay on this line, which is the next property then
	}
}

// only shows nothing but the property at the cursor. What is hidden stays hidden
func (v *tree) only() {
	if n := v.at().n; n != nil && n.parent != nil {
		words := slices.DeleteFunc(filterWords(v.state.filter), func(w string) bool { return !strings.HasPrefix(w, "-") })
		v.state.setFilter(strings.Join(append([]string{n.path}, words...), " "))
	}
}

// back takes the last word of the filter away
func (v *tree) back() bool {
	words := filterWords(v.state.filter)
	if len(words) == 0 {
		return false
	}
	v.state.setFilter(strings.Join(words[:len(words)-1], " "))
	return true
}
