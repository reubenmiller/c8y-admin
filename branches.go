package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// A list can be a tree, e.g. the tenant options by category. The first cell of a row is its branch.
// The branches are rows which are only on the screen. An action on one is for all rows in it

func branchOf(row Row) string {
	if row.Branch || len(row.Cells) == 0 {
		return row.Title
	}
	return row.Cells[0]
}

func byBranch(a, b Row) int {
	x, y := branchOf(a), branchOf(b)
	return cmp.Or(strings.Compare(strings.ToLower(x), strings.ToLower(y)), strings.Compare(x, y),
		strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)), strings.Compare(a.Title, b.Title))
}

func (p *page) tree() bool { return p.list.spec().tree }

// addBranches adds the branches to the rows which match, and leaves out what is folded. A search
// shows all it finds
func (p *page) addBranches(current string) {
	p.matches, p.shown, p.cursor = p.shown, nil, 0
	found := false
	for i, row := range p.matches {
		name := branchOf(row)
		if i == 0 || name != branchOf(p.matches[i-1]) {
			// the id of an option has a key after the slash, so this one is free
			branch := Row{ID: name + "/", Title: name, Branch: true}
			// the branch gets the cursor if the row is folded
			if branch.ID == current || (p.folds(name) && strings.HasPrefix(current, branch.ID)) {
				p.cursor, found = len(p.shown), true
			}
			p.shown = append(p.shown, branch)
		}
		if p.folds(name) {
			continue
		}
		if row.ID == current {
			p.cursor, found = len(p.shown), true
		}
		p.shown = append(p.shown, row)
	}
	if p.search != "" && len(p.shown) > 1 && (!found || p.shown[p.cursor].Branch) {
		p.cursor = min(len(p.shown)-1, p.cursor+1) // to what was searched
	}
}

func (p *page) folds(branch string) bool { return p.search == "" && p.folded[branch] }

// rows are the ones which match the search, also if they are folded, and without the branches
func (p *page) rows() []Row {
	if p.tree() {
		return p.matches
	}
	return p.shown
}

func (p *page) branch() (Row, bool) {
	if p.cursor >= len(p.shown) || !p.shown[p.cursor].Branch {
		return Row{}, false
	}
	return p.shown[p.cursor], true
}

func (p *page) inBranch(name string) []Row {
	var rows []Row
	for _, row := range p.matches {
		if branchOf(row) == name {
			rows = append(rows, row)
		}
	}
	return rows
}

// markedIn returns how many rows of a branch are selected
func (p *page) markedIn(name string) (marked, all int) {
	for _, row := range p.inBranch(name) {
		all++
		if p.isMarked(row.ID) {
			marked++
		}
	}
	return marked, all
}

func (p *page) fold(name string, on bool) {
	if p.folded == nil {
		p.folded = map[string]bool{}
	}
	p.folded[name] = on
	p.applyFilter()
}

// treeKeys returns false if the key is not for the tree
func (p *page) treeKeys(key string) bool {
	if !p.tree() || p.cursor >= len(p.shown) {
		return false
	}
	name := branchOf(p.shown[p.cursor])
	_, on := p.branch()
	switch {
	case key == "enter" && on:
		p.fold(name, !p.folded[name])
	case key == "l":
		if on {
			p.fold(name, false)
		}
	case key == "h" && on:
		p.fold(name, true)
	case key == "h":
		p.cursor = slices.IndexFunc(p.shown, func(row Row) bool { return row.Branch && row.Title == name })
	case key == "z":
		open := slices.ContainsFunc(p.shown, func(row Row) bool { return !row.Branch })
		p.folded = map[string]bool{}
		for _, row := range p.all {
			p.folded[branchOf(row)] = open
		}
		p.applyFilter()
	default:
		return false
	}
	return true
}

// branchLine is the line of a branch, over all columns
func (m *model) branchLine(p *page, i int, words []string, width int) string {
	t, name := m.theme, p.shown[i].Title
	base, bar := lipgloss.NewStyle(), " "
	if i == p.cursor {
		base, bar = base.Background(t.row), symBar
	}
	marked, all := p.markedIn(name)
	mark := " "
	if marked > 0 {
		mark = symSome
		if marked == all {
			mark = symYes
		}
	}
	icon := "▾"
	if p.folds(name) {
		icon = "▸"
	}
	accent, title := base.Foreground(t.accent), base.Bold(true)
	line := accent.Render(bar) + accent.Bold(true).Render(mark+" ") + base.Foreground(t.subtle).Render(icon+" ") +
		highlight(clean(name), words, title, title.Foreground(t.accent).Underline(true)) + base.Foreground(t.subtle).Render(fmt.Sprintf("  %d", all))
	return padStyled(line, width, base)
}

// branchPanel shows the rows of a branch with their values
func (m *model) branchPanel(name string, width, height int) []string {
	rows := m.page().inBranch(name)
	wide := 0
	for _, row := range rows {
		wide = max(wide, ansi.StringWidth(row.Title))
	}
	wide = min(wide, max(6, width/2))
	lines := []string{""}
	for i, row := range rows {
		if len(lines) >= height-1 && i < len(rows)-1 {
			return append(lines, "  "+fg(m.theme.subtle).Render(fmt.Sprintf("and %d more", len(rows)-i)))
		}
		value := ""
		if len(row.Cells) > 1 {
			value = row.Cells[1]
		}
		lines = append(lines, "  "+fg(m.theme.subtle).Render(pad(row.Title, wide))+"  "+ansi.Truncate(value, max(1, width-wide-4), "…"))
	}
	return lines
}
