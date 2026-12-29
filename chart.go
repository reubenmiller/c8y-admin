package main

import (
	"encoding/csv"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/tidwall/gjson"
)

// ---- the section ----

func measurementsSpec() sectionSpec {
	return sectionSpec{empty: fmt.Sprintf("No measurements in the last %d days", activityDays),
		read: func(b Backend, device string, _ []byte) ([]Item, error) {
			docs, err := b.Measurements(device)
			return seriesItems(docs), err
		},
		line: (*model).seriesLine, menu: (*model).seriesMenu}
}

func (m *model) seriesLine(item *Item, cursor bool, width int) string {
	if item == nil {
		return m.valueLine(Item{Title: "Series", Value: "Last value"}, false, width, "Measured")
	}
	return m.valueLine(*item, cursor, width, "")
}

func (m *model) seriesMenu(item *Item) []menuItem {
	if item == nil {
		return nil
	}
	return []menuItem{
		{key: "enter", label: "Chart", short: "chart", reads: true, do: m.openChart},
		{key: "v", label: "JSON of the last measurement", reads: true, do: func() tea.Cmd { m.openItem(*item); return nil }},
	}
}

// ---- the chart ----

const (
	day1       = 24 * time.Hour
	shortSpan  = 5 * time.Minute
	longSpan   = 730 * day1
	usualSpan  = day1
	chartEvery = 6 // times the refresh time: 30 s
	inputTime  = "2006-01-02 15:04"
)

// chartView is the chart of one series, over the page of its device
type chartView struct {
	key  detailKey
	item Item
	span time.Duration
	end  time.Time // zero: it ends now, and follows the time
	auto bool      // the end was not chosen by the user

	gen     int // only the answer of the last read counts
	loading bool
	err     error
	data    *seriesData // of the last read, which can be of another period
}

// point is one value, or the lowest and highest of one step
type point struct {
	at       time.Time
	min, max float64
}

type seriesData struct {
	from, to    time.Time
	step        time.Duration // 0 if each value is here
	points      []point       // the oldest first
	unit        string
	incomplete  bool // the server has more values than it sends
	aggregation string
}

type (
	chartMsg struct {
		chart *chartView
		gen   int
		data  *seriesData
		err   error
	}
	chartTickMsg struct {
		chart *chartView
		gen   int
	}
)

// chartShown is true while the chart is over the page
func (m *model) chartShown() bool {
	c := m.chart
	return c != nil && m.focus == onPage && m.open.key == c.key && m.open.section == measurementsSection
}

// openChart shows the series at the cursor
func (m *model) openChart() tea.Cmd {
	items := m.pageItems()
	if m.open.cursor >= len(items) {
		return nil
	}
	m.chart = &chartView{key: m.open.key, item: items[m.open.cursor], span: usualSpan}
	m.chart.newest(m.now())
	return m.readChart()
}

// newest moves the period to now, or to the last value if there is nothing in the period until now
func (c *chartView) newest(now time.Time) {
	c.end, c.auto = time.Time{}, true
	if at := c.item.Time; !at.IsZero() && at.Before(now.Add(-c.span)) {
		c.end = at.Add(time.Second)
	}
}

func (c *chartView) period(now time.Time) (from, to time.Time) {
	to = c.end
	if to.IsZero() {
		to = now
	}
	return to.Add(-c.span), to
}

// moveTo sets the end of the period. It can't be in the future
func (c *chartView) moveTo(end, now time.Time) {
	c.end, c.auto = end, false
	if !end.Before(now) {
		c.end = time.Time{}
	}
}

// zoom changes the length of the period around its middle
func (c *chartView) zoom(span time.Duration, now time.Time) {
	from, to := c.period(now)
	span = max(shortSpan, min(longSpan, span))
	if span == c.span {
		return
	}
	c.span = span
	c.moveTo(from.Add(to.Sub(from)/2+span/2), now)
}

func (m *model) readChart() tea.Cmd {
	c := m.chart
	c.gen++
	c.loading, c.err = true, nil
	from, to := c.period(m.now())
	backend, gen, device, fragment, series := m.backend, c.gen, c.key.id, c.item.Fragment, c.item.Series
	return func() tea.Msg {
		data, err := readSeries(backend, device, fragment, series, from, to)
		return chartMsg{c, gen, data, err}
	}
}

func (m *model) chartRead(msg chartMsg) tea.Cmd {
	c := msg.chart
	if c != m.chart || msg.gen != c.gen {
		return nil
	}
	c.loading, c.err = false, msg.err
	if msg.err == nil {
		c.data = msg.data
	}
	if !c.end.IsZero() || m.refreshTime == 0 {
		return nil
	}
	return tea.Tick(chartEvery*m.refreshTime, func(time.Time) tea.Msg { return chartTickMsg{c, msg.gen} })
}

func (m *model) chartTick(msg chartTickMsg) tea.Cmd {
	if msg.chart != m.chart || msg.gen != m.chart.gen || !m.chartShown() {
		return nil
	}
	return m.readChart()
}

// ---- the request ----

// aggregations are from the fine to the coarse one. The interval can't be chosen on all tenants
var aggregations = []struct {
	name string
	step time.Duration
	upTo time.Duration // the longest period for which it is used
}{{"", 0, 3 * time.Hour}, {"MINUTELY", time.Minute, day1}, {"HOURLY", time.Hour, 60 * day1}, {"DAILY", day1, math.MaxInt64}}

func readSeries(b Backend, device, fragment, series string, from, to time.Time) (*seriesData, error) {
	at := 0
	for to.Sub(from) > aggregations[at].upTo {
		at++
	}
	for {
		a := aggregations[at]
		params := url.Values{"source": {device}, "series": {fragment + "." + series},
			"dateFrom": {from.UTC().Format(time.RFC3339)}, "dateTo": {to.UTC().Format(time.RFC3339)}}
		if a.name != "" {
			params.Set("aggregationType", a.name)
		}
		body, err := b.Read("/measurement/measurements/series", params)
		if errors.Is(err, errGone) {
			return nil, errors.New("the tenant has no series of measurements for this device")
		} else if err != nil {
			return nil, err
		}
		cut := gjson.GetBytes(body, "truncated").Bool()
		if cut && at < len(aggregations)-1 {
			at++
			continue
		}
		data := parseSeries(body, fragment, series)
		data.from, data.to, data.step, data.aggregation, data.incomplete = from, to, a.step, a.name, cut
		return data, nil
	}
}

// parseSeries reads the values of one series. The times are not sorted, and have any offset
func parseSeries(body []byte, fragment, series string) *seriesData {
	data := &seriesData{}
	answer := gjson.ParseBytes(body)
	column := 0
	for i, s := range answer.Get("series").Array() {
		if i == 0 || (s.Get("type").String() == fragment && s.Get("name").String() == series) {
			column, data.unit = i, text(s, "unit")
		}
	}
	answer.Get("values").ForEach(func(key, values gjson.Result) bool {
		at, err := time.Parse(time.RFC3339, key.String())
		if err != nil {
			at, err = time.Parse("2006-01-02T15:04:05.999999999Z0700", key.String())
		}
		all := values.Array()
		if err != nil || column >= len(all) {
			return true
		}
		low, high := all[column].Get("min"), all[column].Get("max")
		if !usable(low) || !usable(high) {
			return true
		}
		data.points = append(data.points, point{at, min(low.Float(), high.Float()), max(low.Float(), high.Float())})
		return true
	})
	slices.SortFunc(data.points, func(a, b point) int { return a.at.Compare(b.at) })
	return data
}

// usable is false for what can't be drawn, e.g. null or numbers which are too large
func usable(v gjson.Result) bool { return v.Type == gjson.Number && math.Abs(v.Float()) < 1e300 }

// ---- keys ----

var periods = []struct {
	key, label string
	span       time.Duration
}{{"1", "1 hour", time.Hour}, {"2", "6 hours", 6 * time.Hour}, {"3", "24 hours", day1}, {"4", "7 days", 7 * day1}, {"5", "30 days", 30 * day1}}

func (m *model) chartKey(key string) tea.Cmd {
	c, now := m.chart, m.now()
	switch key {
	case "esc", "backspace":
		m.chart = nil
		return nil
	case "q":
		return m.quit()
	case "?":
		m.popup, m.scroll = helpPopup, 0
		return nil
	case "t":
		m.periodMenu()
		return nil
	case "x":
		m.chartMenu()
		return nil
	case "v":
		m.openItem(c.item)
		return nil
	case "y":
		return m.copyValues()
	case "up", "p", "k":
		return m.otherSeries(-1)
	case "down", "n", "j", "↑↓":
		return m.otherSeries(1)
	case "left", "←", "h":
		_, to := c.period(now)
		c.moveTo(to.Add(-c.span/2), now)
	case "right", "→", "l":
		if c.end.IsZero() {
			return nil
		}
		c.moveTo(c.end.Add(c.span/2), now)
	case "+", "=":
		c.zoom(c.span/2, now)
	case "-":
		c.zoom(c.span*2, now)
	case "0":
		c.newest(now)
	case "r":
	default:
		return nil
	}
	return m.readChart()
}

// otherSeries shows the next or previous one, for the same period
func (m *model) otherSeries(by int) tea.Cmd {
	items := m.pageItems()
	if len(items) < 2 {
		return m.notify(noticeInfo, "There is no other series")
	}
	m.open.cursor = (m.open.cursor + by + len(items)) % len(items)
	c := m.chart
	c.item, c.data = items[m.open.cursor], nil
	if c.auto {
		c.newest(m.now())
	}
	return m.readChart()
}

func (m *model) periodMenu() {
	var entries []menuItem
	for _, p := range periods {
		entries = append(entries, menuItem{key: p.key, label: p.label, do: func() tea.Cmd {
			m.chart.span = p.span
			if m.chart.auto {
				m.chart.newest(m.now())
			}
			return m.readChart()
		}})
	}
	m.openMenu("Period", append(entries, menuItem{key: "o", label: "From and to", do: func() tea.Cmd { m.askPeriod(); return nil }}))
}

func parseInput(value string) (time.Time, error) {
	for _, layout := range []string{inputTime, "2006-01-02"} {
		if at, err := time.ParseInLocation(layout, value, time.Local); err == nil {
			return at, nil
		}
	}
	return time.Time{}, errors.New("write it as " + inputTime + " or only the date")
}

func (m *model) askPeriod() {
	from, to := m.chart.period(m.now())
	until := ""
	if !m.chart.end.IsZero() {
		until = to.Local().Format(inputTime)
	}
	check := func(value string) error { _, err := parseInput(value); return err }
	m.ask(form{title: "Period of the chart", button: "Show", note: "Dates are written as " + time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC).Format(inputTime) + ". Without an end, the chart goes on until now.",
		fields: []formField{
			{name: "from", label: "From", value: from.Local().Format(inputTime), needed: true, check: check},
			{name: "to", label: "To", value: until, hint: "now", check: func(value string) error {
				end, err := parseInput(value)
				if start, problem := parseInput(m.form.value("from")); err == nil && problem == nil && !end.After(start) {
					return errors.New("it is not after the start")
				}
				return err
			}},
		},
		done: func(f *form) tea.Cmd {
			now := m.now()
			start, _ := parseInput(f.value("from"))
			end := now
			if value := f.value("to"); value != "" {
				end, _ = parseInput(value)
			}
			if !start.Before(now) {
				return m.notify(noticeError, "The start of the period is not in the past")
			}
			if end.After(now) {
				end = now
			}
			m.chart.span = max(time.Minute, end.Sub(start))
			m.chart.moveTo(end, now)
			return m.readChart()
		}})
}

func (m *model) chartMenu() {
	entry := func(key, label string) menuItem {
		return menuItem{key: key, label: label, do: func() tea.Cmd { return m.chartKey(key) }}
	}
	m.openMenu("Chart of "+m.chart.item.Title, []menuItem{entry("t", "Choose the period"), entry("+", "Zoom in"), entry("-", "Zoom out"),
		entry("left", "Earlier"), entry("right", "Later"), entry("0", "Back to the newest values"), entry("r", "Read again"),
		entry("n", "Next series"), entry("p", "Previous series"), entry("y", "Copy the values as CSV"), entry("v", "JSON of the last measurement")})
}

func (m *model) copyValues() tea.Cmd {
	d := m.chart.data
	if d == nil || len(d.points) == 0 {
		return m.notify(noticeInfo, "There is no value to copy")
	}
	var out strings.Builder
	w := csv.NewWriter(&out)
	_ = w.Write([]string{"time", "min", "max"})
	for _, p := range d.points {
		_ = w.Write([]string{p.at.UTC().Format(time.RFC3339Nano), strconv.FormatFloat(p.min, 'f', -1, 64), strconv.FormatFloat(p.max, 'f', -1, 64)})
	}
	w.Flush()
	return m.copied(out.String(), plural(len(d.points), "value")+" as CSV")
}

// ---- drawing ----

func spanText(d time.Duration) string {
	switch {
	case d == time.Hour:
		return "hour"
	case d >= 2*day1 && d%day1 == 0:
		return fmt.Sprintf("%d days", d/day1)
	case d >= time.Hour && d%time.Hour == 0:
		return fmt.Sprintf("%d hours", d/time.Hour)
	case d >= 2*day1:
		return fmt.Sprintf("%.1f days", d.Hours()/24)
	case d >= 2*time.Hour:
		return fmt.Sprintf("%.1f hours", d.Hours())
	}
	return fmt.Sprintf("%d minutes", int(math.Round(d.Minutes())))
}

func (c *chartView) periodText(now time.Time) string {
	if c.end.IsZero() {
		return "Last " + spanText(c.span) + ", until now"
	}
	from, to := c.period(now)
	return from.Local().Format("Jan 2 15:04") + " to " + to.Local().Format("Jan 2 15:04") + " (" + spanText(c.span) + ")"
}

// chartFrame draws the chart instead of the page
func (m *model) chartFrame() []string {
	t, c := m.theme, m.chart
	width, height := m.width, m.frameHeight()
	inner := max(1, width-2)
	f := frame{color: t.accent, title: bold.Render(c.item.Title) + "  " + fg(t.subtle).Render("of "+m.open.row.Title)}
	if m.popup != noPopup {
		f.color = t.border
	}
	head := " " + c.periodText(m.now())
	if c.loading {
		head += "  " + m.spinner() + " " + fg(t.subtle).Render("Loading")
	}
	lines := []string{head}
	d := c.data
	switch {
	case c.err != nil:
		for _, line := range wrap("Could not read the values: "+clean(c.err.Error())+". Press r to try again.", max(6, inner-2)) {
			lines = append(lines, " "+fg(t.bad).Render(line))
		}
	case d == nil:
		lines = append(lines, "")
	}
	if d != nil && len(d.points) == 0 {
		lines = append(lines, "", " "+fg(t.subtle).Render("No values in this period. Press ← for earlier ones, or t for another period."))
	} else if d != nil {
		footer := m.chartFooter(d, inner-2)
		// the line with the unit, and the two of the time axis
		rows := height - 2 - len(lines) - 3 - len(footer)
		if rows > 8 {
			rows--
			footer = append([]string{""}, footer...)
		}
		if rows >= 2 {
			lines = append(lines, m.plot(d, inner-1, rows)...)
		}
		lines = append(lines, footer...)
	}
	return f.draw(lines, width, height)
}

// chartFooter has the numbers of the values, and how many there are for each time
func (m *model) chartFooter(d *seriesData, width int) []string {
	unit := ""
	if d.unit != "" {
		unit = " " + d.unit
	}
	low, high, sum := d.points[0].min, d.points[0].max, 0.0
	for _, p := range d.points {
		low, high, sum = min(low, p.min), max(high, p.max), sum+p.min/2+p.max/2
	}
	last := d.points[len(d.points)-1]
	value := rounded(last.min)
	if last.max != last.min {
		value += " to " + rounded(last.max)
	}
	average := "Average "
	if d.step > 0 {
		average += "about "
	}
	label := fg(m.theme.subtle).Render
	parts := []string{label("Last ") + bold.Render(value+unit), label("Lowest ") + rounded(low) + unit, label("Highest ") + rounded(high) + unit,
		label(average) + rounded(sum/float64(len(d.points))) + unit, plural(len(d.points), "value")}
	var lines []string
	line := ""
	for _, part := range parts {
		if line != "" && ansi.StringWidth(line)+3+ansi.StringWidth(part) > width {
			lines, line = append(lines, " "+line), ""
		}
		if line != "" {
			line += "   "
		}
		line += part
	}
	lines = append(lines, " "+line)
	step := "All values are shown."
	if d.step > 0 {
		unitName := map[time.Duration]string{time.Minute: "minute", time.Hour: "hour", day1: "day"}[d.step]
		step = fmt.Sprintf("At most 1 value per %s. Line: the middle. Shaded: lowest to highest.", unitName)
	}
	if d.incomplete {
		step = "Only a part of the values: the server sends no more. Choose a shorter period."
	}
	for _, line := range wrap(step, max(6, width)) {
		lines = append(lines, " "+label(line))
	}
	return lines
}

// rounded is a number with a few digits, as averages have many
func rounded(v float64) string {
	if v != 0 && math.Abs(v) >= 1 {
		scale := math.Pow10(max(0, 3-int(math.Log10(math.Abs(v)))))
		v = math.Round(v*scale) / scale
	}
	return number(v)
}

// yAxis returns 3 to 5 round values around the range, and the step between them
func yAxis(low, high float64) (ticks []float64, step float64) {
	if high-low <= math.Max(math.Abs(low), math.Abs(high))*1e-12 {
		around := math.Abs(low) * 0.1
		if around == 0 {
			around = 1
		}
		low, high = low-around, high+around
	}
	power := math.Pow(10, math.Floor(math.Log10(high-low))-1)
	for _, factor := range []float64{1, 2, 2.5, 5, 10, 20, 25, 50, 100} {
		step = factor * power
		first, last := math.Floor(low/step+1e-9), math.Ceil(high/step-1e-9)
		if n := last - first + 1; n <= 5 {
			for i := 0.0; i < max(n, 3); i++ {
				ticks = append(ticks, (first+i)*step)
			}
			break
		}
	}
	return ticks, step
}

func tickLabel(v, step float64) string {
	if math.Abs(v) < step/1000 {
		v = 0
	}
	if math.Abs(v) >= 1e6 || step < 1e-6 {
		return number(v)
	}
	decimals := 0
	for scaled := step; decimals < 7 && math.Abs(scaled-math.Round(scaled)) > 1e-6; scaled *= 10 {
		decimals++
	}
	return strconv.FormatFloat(v, 'f', decimals, 64)
}

// timeTick is one time below the chart
type timeTick struct {
	at    time.Time
	label string
}

var tickSteps = []time.Duration{time.Second, 5 * time.Second, 10 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute,
	10 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour,
	day1, 2 * day1, 5 * day1, 7 * day1, 14 * day1, 30 * day1, 60 * day1, 90 * day1, 180 * day1, 365 * day1}

// timeAxis returns round local times in the period, at most the number which fits
func timeAxis(from, to time.Time, most int) []timeTick {
	step := tickSteps[len(tickSteps)-1]
	for _, s := range tickSteps {
		if to.Sub(from)/s < time.Duration(max(1, most)) {
			step = s
			break
		}
	}
	from, to = from.Local(), to.Local()
	at := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, from.Location())
	var ticks []timeTick
	for !at.After(to) {
		if !at.Before(from) {
			label := at.Format("15:04")
			switch {
			case step >= day1 || (at.Hour() == 0 && at.Minute() == 0 && at.Second() == 0):
				label = at.Format("Jan 2")
			case step < time.Minute:
				label = at.Format("15:04:05")
			}
			ticks = append(ticks, timeTick{at, label})
		}
		if step >= day1 {
			at = at.AddDate(0, 0, int(step/day1))
		} else {
			at = at.Add(step)
		}
	}
	return ticks
}

// gap is the longest time between two values which are joined by a line. Values which come more
// rarely than the step of the request are not a gap, also if they do so only for a part of the
// time: the time which 9 of 10 values need is taken, not the middle
func (d *seriesData) gap() time.Duration {
	if len(d.points) < 2 {
		return 0
	}
	between := make([]time.Duration, len(d.points)-1)
	for i := range between {
		between[i] = d.points[i+1].at.Sub(d.points[i].at)
	}
	slices.Sort(between)
	return 3 * max(d.step, between[(len(between)-1)*9/10])
}

// canvas has the dots of braille characters, 2 next to each other and 4 below each other in a cell
type canvas struct {
	w, h int // cells
	bits []byte
}

var dotBits = [2][4]byte{{0x01, 0x02, 0x04, 0x40}, {0x08, 0x10, 0x20, 0x80}}

func newCanvas(w, h int) canvas { return canvas{w, h, make([]byte, w*h)} }

func (c canvas) set(x, y int) {
	if x >= 0 && y >= 0 && x < 2*c.w && y < 4*c.h {
		c.bits[y/4*c.w+x/2] |= dotBits[x%2][y%4]
	}
}

func (c canvas) line(x0, y0, x1, y1 int) {
	steps := max(x1-x0, x0-x1, y1-y0, y0-y1, 1)
	for i := range steps + 1 {
		part := float64(i) / float64(steps)
		c.set(x0+int(math.Round(part*float64(x1-x0))), y0+int(math.Round(part*float64(y1-y0))))
	}
}

// shade fills every second dot of a column, so that the line stands out also without colors
func (c canvas) shade(x, top, bottom int) {
	for y := top; y <= bottom; y++ {
		if (x+y)%2 == 0 {
			c.set(x, y)
		}
	}
}

// plot has the unit, the chart with its values at the left, and the times below
func (m *model) plot(d *seriesData, width, rows int) []string {
	t := m.theme
	low, high := d.points[0].min, d.points[0].max
	for _, p := range d.points {
		low, high = min(low, p.min), max(high, p.max)
	}
	ticks, step := yAxis(low, high)
	low, high = ticks[0], ticks[len(ticks)-1]
	gutter := ansi.StringWidth(d.unit)
	for _, v := range ticks {
		gutter = max(gutter, ansi.StringWidth(tickLabel(v, step)))
	}
	gutter = min(gutter, max(1, width/3))
	wide := max(1, width-gutter-3)

	line, band := newCanvas(wide, rows), newCanvas(wide, rows)
	span := max(1, d.to.Sub(d.from))
	x := func(at time.Time) int {
		return max(0, min(2*wide-1, int(math.Round(float64(at.Sub(d.from))/float64(span)*float64(2*wide-1)))))
	}
	y := func(v float64) int { return int(math.Round((high - v) / (high - low) * float64(4*rows-1))) }
	gap := d.gap()
	for i, p := range d.points {
		x1, top1, mid1, bottom1 := x(p.at), y(p.max), y(p.min/2+p.max/2), y(p.min)
		line.set(x1, mid1)
		band.shade(x1, top1, bottom1)
		if i == 0 || p.at.Sub(d.points[i-1].at) > gap {
			continue
		}
		q := d.points[i-1]
		x0, top0, mid0, bottom0 := x(q.at), y(q.max), y(q.min/2+q.max/2), y(q.min)
		line.line(x0, mid0, x1, mid1)
		for at := x0 + 1; at < x1; at++ {
			part := float64(at-x0) / float64(x1-x0)
			band.shade(at, top0+int(math.Round(part*float64(top1-top0))), bottom0+int(math.Round(part*float64(bottom1-bottom0))))
		}
	}

	labels := map[int]string{}
	for _, v := range ticks {
		labels[y(v)/4] = tickLabel(v, step)
	}
	right := func(s string) string {
		s = ansi.Truncate(s, gutter, "…")
		return strings.Repeat(" ", gutter-ansi.StringWidth(s)) + s
	}
	out := []string{" " + fg(t.subtle).Render(right(d.unit))}
	for row := range rows {
		axis := "│"
		if labels[row] != "" {
			axis = "┤"
		}
		out = append(out, " "+fg(t.subtle).Render(right(labels[row]))+" "+fg(t.border).Render(axis)+m.dots(line, band, row))
	}

	marks, times := []rune(strings.Repeat("─", wide)), []rune(strings.Repeat(" ", wide+gutter+3))
	free := 0
	for _, tick := range timeAxis(d.from, d.to, wide/10) {
		at := x(tick.at) / 2
		start := max(0, min(at+gutter+3-len(tick.label)/2, len(times)-len(tick.label)))
		if start < free {
			continue
		}
		marks[at] = '┬'
		copy(times[start:], []rune(tick.label))
		free = start + len(tick.label) + 1
	}
	return append(out, " "+strings.Repeat(" ", gutter)+" "+fg(t.border).Render("└"+string(marks)),
		fg(t.subtle).Render(strings.TrimRight(string(times), " ")))
}

// dots is one row of the chart. A cell has one color, so the line wins over the shade
func (m *model) dots(line, band canvas, row int) string {
	var out, run strings.Builder
	accent := false
	flush := func() {
		style := fg(m.theme.subtle)
		if accent {
			style = fg(m.theme.accent)
		}
		if run.Len() > 0 {
			out.WriteString(style.Render(run.String()))
			run.Reset()
		}
	}
	for i := row * line.w; i < (row+1)*line.w; i++ {
		bits, on := line.bits[i], true
		if bits == 0 {
			bits, on = band.bits[i], false
		}
		if bits != 0 && on != accent {
			flush()
			accent = on
		}
		if bits == 0 {
			run.WriteByte(' ')
		} else {
			run.WriteRune(rune(0x2800 + int(bits)))
		}
	}
	flush()
	return out.String()
}
