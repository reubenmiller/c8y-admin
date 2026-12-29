package main

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// wholePeriod is the id of the row with the sum of the period
const wholePeriod = "total"

var periodField = formField{name: "period", label: "Period", kind: choiceField, value: "30d", options: []option{
	{"7d", "last 7 days"}, {"30d", "last 30 days"}, {"90d", "last 90 days"}, {"month", "this month"}, {"lastMonth", "last month"}}}

// periodDates returns the first and the last day of a period, in UTC as the server counts
func periodDates(period string, now time.Time) (from, to string) {
	today := now.UTC().Truncate(24 * time.Hour)
	first := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	start, end := today.AddDate(0, 0, -29), today
	switch period {
	case "7d":
		start = today.AddDate(0, 0, -6)
	case "90d":
		start = today.AddDate(0, 0, -89)
	case "month":
		start = first
	case "lastMonth":
		start, end = first.AddDate(0, -1, 0), first.AddDate(0, 0, -1)
	}
	return start.Format(time.DateOnly), end.Format(time.DateOnly)
}

func (l list) isUsage() bool { return l == usageList || l == usageByTenantList }

// usageRows reads the statistics of the period. read gets a path of the API
func usageRows(read func(string, url.Values) ([]byte, error), q Query, now time.Time) ([]Row, error) {
	from, to := periodDates(q.Filter[periodField.name], now)
	params := url.Values{"dateFrom": {from}, "dateTo": {to}}
	if q.List == usageByTenantList {
		body, err := read("/tenant/statistics/allTenantsSummary", params)
		if err != nil {
			return nil, err
		}
		var rows []Row
		for _, doc := range gjson.ParseBytes(body).Array() {
			rows = append(rows, makeRow(q.List, []byte(doc.Raw)))
		}
		slices.SortStableFunc(rows, func(a, b Row) int {
			requests := func(r Row) int64 { return gjson.GetBytes(r.Doc, "requestCount").Int() }
			return int(requests(b) - requests(a))
		})
		return rows, nil
	}
	sum, err := read("/tenant/statistics/summary", params)
	if err != nil {
		return nil, err
	}
	// the sum has no day of its own
	sum, _ = sjson.DeleteBytes(sum, "day")
	sum, _ = sjson.SetBytes(sum, "dateFrom", from)
	sum, _ = sjson.SetBytes(sum, "dateTo", to)
	params.Set("pageSize", "2000")
	body, err := read("/tenant/statistics", params)
	if err != nil {
		return nil, err
	}
	var days []Row
	for _, doc := range gjson.GetBytes(body, "usageStatistics").Array() {
		days = append(days, makeRow(q.List, []byte(doc.Raw)))
	}
	slices.SortStableFunc(days, func(a, b Row) int { return strings.Compare(b.ID, a.ID) })
	return append([]Row{makeRow(q.List, sum)}, days...), nil
}

func usageRow(doc gjson.Result) Row {
	day := text(doc, "day")
	row := Row{ID: day[:min(len(day), len(time.DateOnly))]}
	row.Title = row.ID
	if day == "" {
		row.ID, row.Title = wholePeriod, "Whole period"
	}
	row.Cells = []string{shown(doc, "requestCount"), shown(doc, "deviceRequestCount"), shown(doc, "deviceCount"),
		bytesOf(doc, "storageSize"), thousands(changes(doc))}
	return row
}

func tenantUsageRow(doc gjson.Result) Row {
	devices := "deviceCount"
	if doc.Get("peakDeviceCount").Int() > 0 {
		devices = "peakDeviceCount"
	}
	return Row{ID: text(doc, "tenantId"), Title: text(doc, "tenantId"), Cells: []string{text(doc, "tenantCompany"),
		shown(doc, "requestCount"), shown(doc, devices), bytesOf(doc, "storageSize"), thousands(changes(doc))}}
}

// changes is the number of created and updated documents
func changes(doc gjson.Result) int64 {
	if total := doc.Get("totalResourceCreateAndUpdateCount"); total.Exists() {
		return total.Int()
	}
	var sum int64
	for _, name := range []string{"alarmsCreatedCount", "alarmsUpdatedCount", "eventsCreatedCount", "eventsUpdatedCount", "inventoriesCreatedCount",
		"inventoriesUpdatedCount", "measurementsCreatedCount", "operationsCreatedCount", "operationsUpdatedCount"} {
		sum += doc.Get(name).Int()
	}
	return sum
}

// count is a number with separators, or nothing if the server does not have it
func shown(doc gjson.Result, path string) string {
	if !doc.Get(path).Exists() {
		return ""
	}
	return thousands(doc.Get(path).Int())
}

func bytesOf(doc gjson.Result, path string) string {
	if !doc.Get(path).Exists() {
		return ""
	}
	return fileSize(doc.Get(path).Int())
}

func thousands(n int64) string {
	digits := strconv.FormatInt(n, 10)
	for i := len(digits) - 3; i > 0 && digits[i-1] != '-'; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return digits
}

// alignRight puts a number at the right end of its column
func alignRight(value string, width int) string {
	return strings.Repeat(" ", max(0, width-ansi.StringWidth(value))) + value
}

// usageOverview has all numbers of a row, in groups
func (m *model) usageOverview(l list, row Row, width int) []string {
	t, doc := m.theme, gjson.ParseBytes(row.Doc)
	var lines []string
	wide := min(22, max(12, width*45/100))
	group := func(title string, pairs ...[2]string) {
		pairs = slices.DeleteFunc(pairs, func(p [2]string) bool { return p[1] == "" })
		if len(pairs) == 0 {
			return
		}
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, "  "+bold.Render(title))
		for _, p := range pairs {
			for i, line := range wrap(p[1], max(6, width-wide-3)) {
				if i > 0 {
					p[0] = ""
				}
				lines = append(lines, "  "+fg(t.subtle).Render(pad(p[0], wide))+" "+line)
			}
		}
	}
	number := func(name, path string) [2]string { return [2]string{name, shown(doc, path)} }
	size := func(name, path string) [2]string { return [2]string{name, bytesOf(doc, path)} }
	switch {
	case l == usageByTenantList:
		created := text(doc, "creationTime")
		group("Tenant", [2]string{"Company", text(doc, "tenantCompany")}, [2]string{"Domain", text(doc, "tenantDomain")},
			[2]string{"Parent", text(doc, "parentTenantId")}, [2]string{"Created", day(created)})
	case row.ID == wholePeriod:
		group("Period", [2]string{"From", text(doc, "dateFrom")}, [2]string{"To", text(doc, "dateTo")})
		for _, chart := range []struct{ name, path string }{{"Requests", "requestCount"}, {"Storage", "storageSize"}} {
			var values []float64
			for _, other := range m.pages[usageList].all {
				if other.ID != wholePeriod {
					values = append(values, gjson.GetBytes(other.Doc, chart.path).Float())
				}
			}
			if len(values) > 1 {
				lines = append(lines, "  "+fg(t.subtle).Render(pad(chart.name+" by day", wide))+" "+
					fg(t.info).Render(strings.TrimLeft(sparkline(values, max(6, width-wide-3)), " ")))
			}
		}
	}
	group("Requests", number("All requests", "requestCount"), number("Of devices", "deviceRequestCount"))
	group("Devices", number("All devices", "deviceCount"), number("Most devices", "peakDeviceCount"), number("Endpoints", "deviceEndpointCount"),
		number("With child devices", "deviceWithChildrenCount"), number("Most with children", "peakDeviceWithChildrenCount"))
	group("Storage", size("Used", "storageSize"), size("Most used", "peakStorageSize"))
	group("Created and updated", number("Total", "totalResourceCreateAndUpdateCount"),
		number("Alarms created", "alarmsCreatedCount"), number("Alarms updated", "alarmsUpdatedCount"),
		number("Events created", "eventsCreatedCount"), number("Events updated", "eventsUpdatedCount"),
		number("Inventory created", "inventoriesCreatedCount"), number("Inventory updated", "inventoriesUpdatedCount"),
		number("Measurements created", "measurementsCreatedCount"),
		number("Operations created", "operationsCreatedCount"), number("Operations updated", "operationsUpdatedCount"))
	use := func(cpu, memory gjson.Result) string {
		if !cpu.Exists() && !memory.Exists() {
			return ""
		}
		return fmt.Sprintf("%s mCPU, %s MB", thousands(cpu.Int()), thousands(memory.Int()))
	}
	services := [][2]string{{"Total", use(doc.Get("resources.cpu"), doc.Get("resources.memory"))}}
	for _, service := range doc.Get("resources.usedBy").Array() {
		value := use(service.Get("cpu"), service.Get("memory"))
		if cause := text(service, "cause"); cause != "" {
			value += " (" + strings.ToLower(cause) + ")"
		}
		services = append(services, [2]string{text(service, "name"), value})
	}
	group("Microservices", services...)
	var apps []string
	for _, app := range doc.Get("subscribedApplications").Array() {
		apps = append(apps, clean(app.String()))
	}
	group("Applications", [2]string{"Subscribed", strings.Join(apps, ", ")})
	return lines
}
