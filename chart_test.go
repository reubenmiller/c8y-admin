package main

import (
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

var chartNow = time.Date(2026, 12, 28, 10, 30, 0, 0, time.UTC)

const seriesPath = "/measurement/measurements/series"

// seriesAnswer has one value for each step before chartNow, without the steps which are left out
func seriesAnswer(n int, step time.Duration, value func(i int) (float64, float64), left ...int) string {
	var values []string
	for i := range n {
		if slices.Contains(left, i) {
			continue
		}
		low, high := value(i)
		values = append(values, fmt.Sprintf(`"%s":[{"min":%g,"max":%g}]`, chartNow.Add(-time.Duration(n-i)*step).Format("2006-01-02T15:04:05.000Z07:00"), low, high))
	}
	return `{"series":[{"name":"T","type":"c8y_Temp","unit":"C"}],"truncated":false,"values":{` + strings.Join(values, ",") + `}}`
}

func startChart(t *testing.T, at time.Time, answer string) (*fakeBackend, *model) {
	t.Helper()
	b, m := startDevices(t, "dev")
	doc := func(at time.Time) []byte {
		return fmt.Appendf(nil, `{"time":"%s","c8y_Temp":{"T":{"value":21.5,"unit":"C"}},"demo.a b":{"in.let":{"value":4}}}`, at.Format(time.RFC3339))
	}
	b.measurements = [][]byte{doc(at)}
	b.answers = map[string]string{seriesPath: answer}
	press(m, "r enter 5")
	return b, m
}

func lastAsked(t *testing.T, b *fakeBackend) url.Values {
	t.Helper()
	for _, asked := range slices.Backward(b.asked) {
		if path, query, _ := strings.Cut(asked, "?"); path == seriesPath {
			values, err := url.ParseQuery(query)
			if err != nil {
				t.Fatal(err)
			}
			return values
		}
	}
	t.Fatal("no request for a series")
	return nil
}

func wantPeriod(t *testing.T, b *fakeBackend, from, to, aggregation string) {
	t.Helper()
	got := lastAsked(t, b)
	if got.Get("dateFrom") != from || got.Get("dateTo") != to || got.Get("aggregationType") != aggregation {
		t.Errorf("asked %v, want %s to %s %q", got, from, to, aggregation)
	}
}

var wave = seriesAnswer(96, 15*time.Minute, func(i int) (float64, float64) { return float64(i % 10), float64(i%10 + 2) }, 40, 41, 42, 43, 44, 45, 46, 47, 48, 49, 50, 51)

func TestOpenTheChartOfASeries(t *testing.T) {
	b, m := startChart(t, chartNow.Add(-time.Minute), wave)
	wantText(t, m, "Measure 2", "Series", "Last value", "enter chart")
	press(m, "enter")
	wantText(t, m, "c8y_Temp.T", "of Pump 1", "Last 24 hours, until now", "12", "Lowest 0 C", "Highest 11 C", "Average about", "84 values",
		"1 value per minute", "t period")
	lacksText(t, m, "O hide")
	wantPeriod(t, b, "2026-12-27T10:30:00Z", "2026-12-28T10:30:00Z", "MINUTELY")
	if got := lastAsked(t, b); got.Get("source") != "101" || got.Get("series") != "c8y_Temp.T" {
		t.Errorf("asked %v", got)
	}
	press(m, "esc")
	wantText(t, m, "Measure 2", "enter chart")
	if m.open.cursor != 0 {
		t.Errorf("cursor %d", m.open.cursor)
	}
}

func TestChartKeepsTheNamesOfTheSeries(t *testing.T) {
	b, m := startChart(t, chartNow, wave)
	press(m, "down enter")
	if got := lastAsked(t, b).Get("series"); got != "demo.a b.in.let" {
		t.Errorf("series %q", got)
	}
	press(m, "p")
	wantText(t, m, "c8y_Temp.T")
	press(m, "n esc")
	if m.open.cursor != 1 {
		t.Errorf("cursor %d", m.open.cursor)
	}
}

func TestPeriodsOfTheChart(t *testing.T) {
	b, m := startChart(t, chartNow, wave)
	press(m, "enter t")
	wantText(t, m, "Period", "Last 10 minutes", "Last 30 minutes", "Last hour", "Last 3 hours", "Last 6 hours", "Last 12 hours", "Last 24 hours", "Last 7 days", "Last 30 days", "From and to")
	press(m, "1")
	wantPeriod(t, b, "2026-12-28T10:20:00Z", "2026-12-28T10:30:00Z", "")
	wantText(t, m, "Last 10 minutes, until now")
	press(m, "t 4")
	wantPeriod(t, b, "2026-12-28T07:30:00Z", "2026-12-28T10:30:00Z", "")
	press(m, "t 6")
	wantPeriod(t, b, "2026-12-27T22:30:00Z", "2026-12-28T10:30:00Z", "MINUTELY")
	press(m, "t 3")
	wantPeriod(t, b, "2026-12-28T09:30:00Z", "2026-12-28T10:30:00Z", "")
	wantText(t, m, "Last hour, until now", "All values are shown")
	press(m, "t 8")
	wantPeriod(t, b, "2026-12-21T10:30:00Z", "2026-12-28T10:30:00Z", "HOURLY")
	// never into the future
	n := len(b.asked)
	press(m, "right")
	if len(b.asked) != n {
		t.Errorf("read again: %v", b.asked[n:])
	}
	press(m, "t 7 left")
	wantPeriod(t, b, "2026-12-26T22:30:00Z", "2026-12-27T22:30:00Z", "MINUTELY")
	press(m, "right")
	wantPeriod(t, b, "2026-12-27T10:30:00Z", "2026-12-28T10:30:00Z", "MINUTELY")
	if !m.chart.end.IsZero() {
		t.Errorf("does not follow the time: %v", m.chart.end)
	}
	press(m, "+")
	wantPeriod(t, b, "2026-12-27T16:30:00Z", "2026-12-28T04:30:00Z", "MINUTELY")
	press(m, "0")
	wantPeriod(t, b, "2026-12-27T22:30:00Z", "2026-12-28T10:30:00Z", "MINUTELY")
	press(m, "- - - - - - - - - - -")
	wantText(t, m, "Last 730 days", "1 value per day")
}

func TestOwnPeriodOfTheChart(t *testing.T) {
	b, m := startChart(t, chartNow, wave)
	press(m, "enter t o")
	wantText(t, m, "Period of the chart", "From", "To", "now")
	m.form.fields[0].value = "2026-12-01 00:00"
	m.form.fields[1].value = "2026-11-01"
	m.form.at = 1
	press(m, "enter")
	wantText(t, m, "To: it is not after the start")
	m.form.fields[1].value = "2026-12-02 00:00"
	press(m, "enter")
	day := func(d, h int) string {
		return time.Date(2026, 12, d, h, 0, 0, 0, time.Local).UTC().Format(time.RFC3339)
	}
	wantPeriod(t, b, day(1, 0), day(2, 0), "MINUTELY")
	wantText(t, m, "Dec 1 00:00 to Dec 2 00:00 (24 hours)")
}

func TestChartEndsAtAnOldValue(t *testing.T) {
	b, m := startChart(t, chartNow.Add(-72*time.Hour), wave)
	press(m, "enter")
	wantPeriod(t, b, "2026-12-24T10:30:01Z", "2026-12-25T10:30:01Z", "MINUTELY")
	lacksText(t, m, "until now")
}

func TestChartCopiesTheValues(t *testing.T) {
	// not sorted, with an offset, and with a step without a value
	_, m := startChart(t, chartNow, `{"series":[{"name":"T","type":"c8y_Temp","unit":"C"}],"values":{`+
		`"2026-12-28T11:00:00.000+01:00":[{"min":2,"max":3}],"2026-12-28T09:00:00.500Z":[{"min":1,"max":1}],"2026-12-28T09:30:00.000Z":[null]}}`)
	var copied string
	m.copyText = func(text string) tea.Cmd { copied = text; return nil }
	press(m, "enter y")
	if want := "time,min,max\n2026-12-28T09:00:00.5Z,1,1\n2026-12-28T10:00:00Z,2,3\n"; copied != want {
		t.Errorf("copied %q", copied)
	}
	wantText(t, m, "Copied 2 values as CSV", "Last 2 to 3 C")
}

type cutBackend struct{ *fakeBackend }

func (b cutBackend) Read(path string, params url.Values) ([]byte, error) {
	body, err := b.fakeBackend.Read(path, params)
	if a := params.Get("aggregationType"); path == seriesPath && a != "HOURLY" {
		body = []byte(strings.Replace(string(body), `"truncated":false`, `"truncated":true`, 1))
	}
	return body, err
}

func TestChartReadsAgainIfValuesAreLeftOut(t *testing.T) {
	b := &fakeBackend{answers: map[string]string{seriesPath: wave}}
	data, err := readSeries(cutBackend{b}, "101", "c8y_Temp", "T", chartNow.Add(-time.Hour), chartNow)
	if err != nil || data.step != time.Hour || data.incomplete || len(b.asked) != 3 {
		t.Errorf("%+v %v %v", data, err, b.asked)
	}
}

func TestLateAnswersOfTheChartAreIgnored(t *testing.T) {
	_, m := startChart(t, chartNow, wave)
	press(m, "enter")
	old := send(m, "left")
	send(m, "left")
	wantText(t, m, "Loading", "84 values") // the old chart stays
	gen := m.chart.gen
	drain(m, old)
	if !m.chart.loading || m.chart.gen != gen {
		t.Error("the answer for the old period was used")
	}
}

func TestChartWithFewValues(t *testing.T) {
	for name, answer := range map[string]string{
		"none":     `{"series":[],"values":{}}`,
		"one":      seriesAnswer(1, time.Minute, func(int) (float64, float64) { return -5, -5 }),
		"constant": seriesAnswer(20, time.Hour, func(int) (float64, float64) { return 0, 0 }),
		"negative": seriesAnswer(20, time.Hour, func(i int) (float64, float64) { return -1e7 - float64(i), -3 }),
		"tiny":     seriesAnswer(20, time.Hour, func(i int) (float64, float64) { return float64(i) * 1e-9, 2e-8 }),
		"huge":     seriesAnswer(20, time.Hour, func(i int) (float64, float64) { return float64(i), 1e299 }),
	} {
		_, m := startChart(t, chartNow, answer)
		press(m, "enter")
		for _, size := range [][2]int{{80, 24}, {140, 40}, {40, 10}, {20, 5}, {5, 2}} {
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			for _, keys := range []string{"+", "x", "esc", "t", "esc", "?", "esc"} {
				press(m, keys)
				lines := strings.Split(screenText(m), "\n")
				if len(lines) > size[1] {
					t.Errorf("%s %v %q: %d lines", name, size, keys, len(lines))
				}
				for _, line := range lines {
					if ansi.StringWidth(line) > size[0] || strings.Contains(line, "NaN") || strings.Contains(line, "Inf ") {
						t.Errorf("%s %v %q: %q", name, size, keys, line)
					}
				}
			}
		}
	}
	_, m := startChart(t, chartNow, `{"series":[],"values":{}}`)
	press(m, "enter")
	wantText(t, m, "No values in this period")
}

func TestJSONOfTheLastMeasurement(t *testing.T) {
	_, m := startChart(t, chartNow, wave)
	press(m, "v")
	wantText(t, m, "c8y_Temp", "value: 21.5")
}

func TestAxis(t *testing.T) {
	for _, c := range [][2]float64{{0, 1}, {3, 3}, {-7, 12}, {19.93, 20.04}, {0, 0}, {-1e12, 5}, {1.2e-8, 1.9e-8}, {99, 101}} {
		ticks, step := yAxis(c[0], c[1])
		if len(ticks) < 3 || len(ticks) > 5 || ticks[0] > c[0]+step*1e-6 || ticks[len(ticks)-1] < c[1]-step*1e-6 {
			t.Errorf("%v: %v", c, ticks)
		}
	}
	for _, span := range []time.Duration{time.Minute, time.Hour, day1, 7 * day1, 30 * day1, longSpan} {
		if ticks := timeAxis(chartNow.Add(-span), chartNow, 7); len(ticks) < 2 || len(ticks) > 8 {
			t.Errorf("%v: %v", span, ticks)
		}
	}
}

func TestChartHasNoLineOverAGap(t *testing.T) {
	_, m := startChart(t, chartNow, seriesAnswer(24, time.Hour, func(int) (float64, float64) { return 5, 5 }, 8, 9, 10, 11, 12, 13, 14, 15))
	press(m, "enter")
	for line := range strings.SplitSeq(screenText(m), "\n") {
		if strings.Contains(line, "⠤") || strings.Contains(line, "⠒") {
			chart := []rune(line)
			if middle := string(chart[len(chart)*45/100 : len(chart)*60/100]); strings.TrimSpace(middle) != "" {
				t.Errorf("drawn in the gap: %q", line)
			}
		}
	}
	if os.Getenv("SNAPSHOTS") != "" {
		t.Log("\n" + screenText(m))
	}
}

func bigData(n int) *seriesData {
	d := &seriesData{from: chartNow.Add(-day1), to: chartNow, unit: "C", step: time.Minute}
	for i := range n {
		d.points = append(d.points, point{d.from.Add(time.Duration(i) * day1 / time.Duration(n)), float64(i % 97), float64(i%97 + 9)})
	}
	return d
}

func TestDrawingManyValuesIsFast(t *testing.T) {
	_, m := startChart(t, chartNow, wave)
	press(m, "enter")
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m.chart.data = bigData(5000)
	start := time.Now()
	for range 10 {
		m.chartFrame()
	}
	if took := time.Since(start) / 10; took > 10*time.Millisecond && !raceEnabled() {
		t.Errorf("drawing takes %v", took)
	}
}

func BenchmarkChart(b *testing.B) {
	m := newModel(&fakeBackend{}, Session{})
	m.width, m.height = 140, 40
	m.open = &openPage{}
	m.chart = &chartView{data: bigData(5000), span: day1}
	for b.Loop() {
		m.chartFrame()
	}
}

func TestChartUntilNowIsReadAgain(t *testing.T) {
	_, m := startChart(t, chartNow, wave)
	press(m, "enter")
	m.refreshTime = time.Millisecond
	answer := func() tea.Msg { return chartMsg{chart: m.chart, gen: m.chart.gen, data: m.chart.data} }
	_, cmd := m.Update(answer())
	if cmd == nil {
		t.Fatal("not read again")
	}
	tick := chartTickMsg{m.chart, m.chart.gen}
	if m.chartTick(tick) == nil || m.chartTick(tick) != nil {
		t.Error("an old tick reads again, or a new one does not")
	}
	// an earlier period does not change
	m.chart.end = chartNow.Add(-time.Hour)
	if m.chartRead(answer().(chartMsg)) != nil {
		t.Error("waits to read an earlier period again")
	}
}
