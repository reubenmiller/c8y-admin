package main

import (
	"hash/fnv"
	"net/http"
	"time"
)

// The fake server has one constant day of usage. These are made-up numbers for each day of the
// asked period, which are the same each time

// noise is a number below n, which only depends on the key
func noise(key string, n int) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return int(h.Sum32() % uint32(n))
}

// days are the days from dateFrom to dateTo, but not more than a year
func days(r *http.Request) []time.Time {
	from, err := time.Parse(time.DateOnly, r.URL.Query().Get("dateFrom"))
	if err != nil {
		from = time.Now().AddDate(0, 0, -29)
	}
	to, err := time.Parse(time.DateOnly, r.URL.Query().Get("dateTo"))
	if err != nil {
		to = time.Now()
	}
	var found []time.Time
	for day := from; !day.After(to) && len(found) < 366; day = day.AddDate(0, 0, 1) {
		found = append(found, day)
	}
	return found
}

// dayUsage is one day of a tenant. size is between 1 and 20
func dayUsage(tenant string, size int, day time.Time) map[string]any {
	key := tenant + day.Format(time.DateOnly)
	requests := size*4000 + noise(key+"r", 1500*size)
	busy := 100
	if day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
		busy = 60
	}
	requests = requests * busy / 100
	created := map[string]int{
		"alarmsCreatedCount": noise(key+"a", 9*size), "alarmsUpdatedCount": noise(key+"b", 5*size),
		"eventsCreatedCount": noise(key+"c", 90*size), "eventsUpdatedCount": noise(key+"d", 3*size),
		"inventoriesCreatedCount": noise(key+"e", 2*size), "inventoriesUpdatedCount": noise(key+"f", 40*size),
		"measurementsCreatedCount": requests / 2, "operationsCreatedCount": noise(key+"g", 4*size), "operationsUpdatedCount": noise(key+"h", 8*size),
	}
	doc := map[string]any{
		"day":          day.Format(time.DateOnly) + "T00:00:00.000Z",
		"deviceCount":  12 * size,
		"requestCount": requests, "deviceRequestCount": requests * 4 / 5,
		"deviceEndpointCount": 3 * size, "deviceWithChildrenCount": size,
		// it grows from day to day
		"storageSize":            size*40_000_000 + int(day.Unix()/86400-20000)*size*90_000,
		"subscribedApplications": []string{"cockpit", "devicemanagement", "administration"},
		"resources": map[string]any{"cpu": 500 * size, "memory": 512 * size, "usedBy": []map[string]any{
			{"name": "smartrule", "cpu": 200 * size, "memory": 256 * size, "cause": "Owner"},
			{"name": "oee", "cpu": 300 * size, "memory": 256 * size, "cause": "Subscription"},
		}},
	}
	total := 0
	for name, n := range created {
		doc[name] = n
		total += n
	}
	doc["totalResourceCreateAndUpdateCount"] = total
	return doc
}

// sum adds the numbers of the days. The devices and the storage are the ones of the last day
func sum(tenant string, size int, period []time.Time) map[string]any {
	total := map[string]any{}
	for _, day := range period {
		for name, value := range dayUsage(tenant, size, day) {
			if n, ok := value.(int); ok && name != "deviceCount" && name != "deviceEndpointCount" && name != "deviceWithChildrenCount" && name != "storageSize" {
				old, _ := total[name].(int)
				total[name] = old + n
			} else {
				total[name] = value
			}
		}
	}
	delete(total, "day")
	return total
}

// usage answers the statistics of the own tenant, and of all tenants
func usage(devices *agent) *http.ServeMux {
	const own, size = "t12345", 8
	mux := http.NewServeMux()
	mux.HandleFunc("GET /tenant/statistics", func(w http.ResponseWriter, r *http.Request) {
		found := []any{}
		for _, day := range days(r) {
			found = append(found, dayUsage(own, size, day))
		}
		answer(w, http.StatusOK, map[string]any{"usageStatistics": found, "statistics": map[string]any{"currentPage": 1, "pageSize": 2000}})
	})
	mux.HandleFunc("GET /tenant/statistics/summary", func(w http.ResponseWriter, r *http.Request) {
		answer(w, http.StatusOK, sum(own, size, days(r)))
	})
	mux.HandleFunc("GET /tenant/statistics/allTenantsSummary", func(w http.ResponseWriter, r *http.Request) {
		var found struct {
			Tenants []struct{ ID, Company, Domain string }
		}
		if err := devices.request(http.MethodGet, "/tenant/tenants?pageSize=2000", nil, &found); err != nil {
			fail(w, http.StatusBadGateway, err.Error())
			return
		}
		period := days(r)
		all := []any{}
		add := func(id, company, domain string, size int) {
			doc := sum(id, size, period)
			doc["tenantId"], doc["tenantCompany"], doc["tenantDomain"] = id, company, domain
			doc["creationTime"], doc["parentTenantId"] = "2025-03-01T08:00:00Z", own
			doc["peakDeviceCount"], doc["peakDeviceWithChildrenCount"] = 13*size, size+1
			doc["peakStorageSize"], _ = doc["storageSize"].(int)
			all = append(all, doc)
		}
		add(own, "Demo", "demo.example.com", size)
		for _, t := range found.Tenants {
			if t.ID != own {
				add(t.ID, t.Company, t.Domain, 1+noise(t.ID, 12))
			}
		}
		answer(w, http.StatusOK, all)
	})
	return mux
}
