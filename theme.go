package main

import (
	"image/color"

	"charm.land/lipgloss/v2"
)

// theme has the colors for a dark or a light terminal. Bubble Tea reduces them if the terminal
// has fewer. No state is shown by color alone
type theme struct {
	dark                                                                  bool
	accent, onAccent, onFocus, subtle, border, row, chip, good, bad, info color.Color
	// hues are for the groups, so the same group is easy to find in many rows
	hues []color.Color
}

func newTheme(dark bool) theme {
	pick := lipgloss.LightDark(dark)
	c := func(light, dark string) color.Color { return pick(lipgloss.Color(light), lipgloss.Color(dark)) }
	return theme{
		dark:     dark,
		accent:   c("#9A6700", "#FFBE00"),
		onAccent: c("#FFFFFF", "#212121"),
		onFocus:  c("#FFFFFF", "#17191E"),
		subtle:   c("#6B7280", "#8B929E"),
		border:   c("#CBD0D8", "#454B57"),
		row:      c("#FFF3CF", "#2C313A"),
		chip:     c("#E9ECF1", "#383E49"),
		good:     c("#1A7F37", "#62D196"),
		bad:      c("#C62828", "#FF8080"),
		info:     c("#0B5CAD", "#7DB9FF"),
		hues: []color.Color{
			c("#0B5CAD", "#8CC2FF"), c("#7A3E9D", "#D3A6FF"), c("#1A7F37", "#7FDCA4"),
			c("#A2470B", "#FFB38A"), c("#0F766E", "#74DBD1"), c("#A61E5C", "#FF9FC6"),
		},
	}
}

func fg(c color.Color) lipgloss.Style { return lipgloss.NewStyle().Foreground(c) }

var bold = lipgloss.NewStyle().Bold(true)

// symbols of the screen
const (
	symOn     = "●"
	symOff    = "○"
	symYes    = "✓"
	symNo     = "✕"
	symSome   = "◐"
	symAdd    = "+"
	symRemove = "−"
	symBar    = "▌"
	symWarn   = "!"
)

var spinner = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
