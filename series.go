package main

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tidwall/gjson"
)

// seriesItems converts measurements, the newest first, to one line for each series: the last value
// and a small chart of the values before
func seriesItems(docs [][]byte) []Item {
	type series struct {
		fragment, series string // as they are in the JSON, for requests
		name, unit       string
		at               time.Time
		values           []float64 // the newest first
		doc              []byte
	}
	var all []*series
	known := map[string]*series{}
	for _, doc := range docs {
		parsed := gjson.ParseBytes(doc)
		at := when(parsed, "time")
		parsed.ForEach(func(fragment, value gjson.Result) bool {
			if !value.IsObject() || fragment.String() == "source" {
				return true
			}
			value.ForEach(func(name, point gjson.Result) bool {
				if point.Get("value").Type != gjson.Number {
					return true
				}
				key := fragment.String() + "\x00" + name.String()
				s := known[key]
				if s == nil {
					s = &series{fragment: fragment.String(), series: name.String(), name: clean(fragment.String() + "." + name.String()),
						unit: text(point, "unit"), at: at, doc: doc}
					known[key] = s
					all = append(all, s)
				}
				s.values = append(s.values, point.Get("value").Float())
				return true
			})
			return true
		})
	}
	slices.SortStableFunc(all, func(a, b *series) int { return strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name)) })
	var items []Item
	for _, s := range all {
		items = append(items, Item{ID: s.fragment + "\x00" + s.series, Fragment: s.fragment, Series: s.series, Title: s.name, Time: s.at, Doc: s.doc,
			Value: strings.TrimSpace(number(s.values[0]) + " " + s.unit), Values: s.values})
	}
	return items
}

func number(v float64) string {
	if math.Abs(v) >= 1e15 || (v != 0 && math.Abs(v) < 1e-3) {
		return strconv.FormatFloat(v, 'g', 5, 64)
	}
	if math.Abs(v) >= 1e6 {
		digits := strconv.FormatFloat(math.Abs(v), 'f', 0, 64)
		for i := len(digits) - 3; i > 0; i -= 3 {
			digits = digits[:i] + "," + digits[i:]
		}
		if v < 0 {
			digits = "-" + digits
		}
		return digits
	}
	return strings.TrimSuffix(strings.TrimRight(strconv.FormatFloat(v, 'f', 3, 64), "0"), ".")
}

var bars = []rune("▁▂▃▄▅▆▇█")

// sparkline draws values, which are the newest first, as a line of bars with the newest at the right
func sparkline(values []float64, width int) string {
	if len(values) < 2 || width <= 0 {
		return strings.Repeat(" ", max(0, width))
	}
	values = slices.Clone(values)
	slices.Reverse(values)
	n := min(width, len(values))
	points := make([]float64, n)
	for i := range points {
		// the average of what is in one bar
		part := values[i*len(values)/n : (i+1)*len(values)/n]
		for _, v := range part {
			points[i] += v / float64(len(part))
		}
	}
	low, high := slices.Min(points), slices.Max(points)
	var out strings.Builder
	out.WriteString(strings.Repeat(" ", width-n))
	for _, v := range points {
		at := 0
		if high > low {
			at = int((v - low) / (high - low) * float64(len(bars)-1))
		}
		out.WriteRune(bars[at])
	}
	return out.String()
}
