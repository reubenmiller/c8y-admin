package main

import (
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// frame draws a box with a title in its border. The lines are cut or filled to its size
type frame struct {
	title, right string // styled, in the top border
	bottom       string // styled, in the bottom border
	color        color.Color
	// scrollbar: the part of the content which is visible
	offset, total int
}

// draw returns exactly h lines which are w cells wide. The content has w-2 cells
func (f frame) draw(lines []string, w, h int) []string {
	w, h = max(w, 4), max(h, 2)
	line := fg(f.color)
	edge := func(left, title, right, corner string) string {
		if title != "" {
			title = " " + ansi.Truncate(title, max(0, w-6), "…") + " "
		}
		if right != "" {
			right = " " + right + " "
		}
		if ansi.StringWidth(title)+ansi.StringWidth(right)+4 > w {
			right = ""
		}
		fill := max(0, w-4-ansi.StringWidth(title)-ansi.StringWidth(right))
		return line.Render(left+"─") + title + line.Render(strings.Repeat("─", fill)) + right + line.Render("─"+corner)
	}
	rows := h - 2
	from, to := rows, rows
	if f.total > rows && rows > 0 {
		size := max(1, rows*rows/f.total)
		from = f.offset * (rows - size) / (f.total - rows)
		to = from + size
	}
	out := []string{edge("╭", f.title, f.right, "╮")}
	for i := range rows {
		content := ""
		if i < len(lines) {
			content = lines[i]
		}
		side := line.Render("│")
		if i >= from && i < to {
			side = line.Render("┃")
		}
		out = append(out, line.Render("│")+pad(content, w-2)+side)
	}
	return append(out, edge("╰", f.bottom, "", "╯"))
}

// beside puts blocks next to each other
func beside(blocks ...[]string) []string {
	var lines []string
	for _, block := range blocks {
		for i, line := range block {
			if i >= len(lines) {
				lines = append(lines, "")
			}
			lines[i] += line
		}
	}
	return lines
}

// overlay draws a box over the lines, which become dim
func overlay(lines, box []string, x, y, width int, dim lipgloss.Style) []string {
	for i := range lines {
		plain := pad(ansi.Strip(lines[i]), width)
		if i < y || i >= y+len(box) {
			lines[i] = dim.Render(plain)
			continue
		}
		boxWidth := ansi.StringWidth(box[i-y])
		lines[i] = dim.Render(ansi.Truncate(plain, x, "")) + box[i-y] + dim.Render(ansi.TruncateLeft(plain, x+boxWidth, ""))
	}
	return lines
}

// highlight marks the words of the search in a text
func highlight(text string, words []string, normal, found lipgloss.Style) string {
	lower := strings.ToLower(text)
	if len(words) == 0 || len(lower) != len(text) {
		return normal.Render(text)
	}
	hit := make([]bool, len(text))
	for _, word := range words {
		for from := 0; ; {
			i := strings.Index(lower[from:], word)
			if i < 0 {
				break
			}
			for j := from + i; j < from+i+len(word); j++ {
				hit[j] = true
			}
			from += i + len(word)
		}
	}
	var out strings.Builder
	for start := 0; start < len(text); {
		end := start
		for end < len(text) && hit[end] == hit[start] {
			end++
		}
		style := normal
		if hit[start] {
			style = found
		}
		out.WriteString(style.Render(text[start:end]))
		start = end
	}
	return out.String()
}

// wrap breaks a text only after a space or a comma, so the flags of a command stay whole. A
// longer word is cut
func wrap(s string, width int) []string {
	var lines []string
	line := ""
	for word := range strings.SplitAfterSeq(strings.ReplaceAll(s, ",", ",\x00"), " ") {
		for part := range strings.SplitSeq(word, "\x00") {
			if ansi.StringWidth(line)+ansi.StringWidth(strings.TrimRight(part, " ")) > width {
				lines = append(lines, strings.TrimRight(line, " "))
				line = ""
			}
			for ansi.StringWidth(strings.TrimRight(part, " ")) > width {
				head := ansi.Truncate(part, width, "")
				lines = append(lines, head)
				part = part[len(head):]
			}
			line += part
		}
	}
	return append(lines, strings.TrimRight(line, " "))
}

// pad makes the text exactly width cells wide
func pad(s string, width int) string {
	s = ansi.Truncate(s, max(0, width), "…")
	return s + strings.Repeat(" ", max(0, width-ansi.StringWidth(s)))
}
