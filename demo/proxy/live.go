package main

import (
	"log"
	"math"
	"math/rand/v2"
	"net/http"
	"slices"
	"time"
)

// liveData lets the first chillers send values, and now and then an event or an alarm, so that
// there is something to see which changes. demo.sh turns it on
func (a *agent) liveData() {
	names := []string{"Chiller 005", "Chiller 010", "Chiller 015"}
	var devices []string
	for n := 0; ; n++ {
		time.Sleep(5 * time.Second)
		if len(devices) < len(names) {
			var found struct{ ManagedObjects []struct{ ID, Name string } }
			if err := a.request(http.MethodGet, "/inventory/managedObjects?fragmentType=c8y_IsDevice&pageSize=2000", nil, &found); err != nil {
				log.Print(err)
				continue
			}
			devices = nil
			for _, d := range found.ManagedObjects {
				if slices.Contains(names, d.Name) {
					devices = append(devices, d.ID)
				}
			}
			continue
		}
		now := time.Now().UTC().Format(time.RFC3339)
		for i, id := range devices {
			value := func(base, by float64) float64 {
				return math.Round((base+by*math.Sin(float64(n)/9+float64(i))+rand.Float64()*by/5)*100) / 100
			}
			a.send("/measurement/measurements", map[string]any{"source": map[string]string{"id": id}, "time": now, "type": "demo_Environment",
				"c8y_Temperature": map[string]any{"T": map[string]any{"value": value(21+float64(i), 5), "unit": "C"}},
				"demo_Pressure": map[string]any{"inlet": map[string]any{"value": value(4, 1), "unit": "bar"},
					"outlet": map[string]any{"value": value(3.4, 0.3), "unit": "bar"}}})
		}
		device := devices[n%len(devices)]
		source := map[string]string{"id": device}
		if n%3 == 0 {
			a.send("/event/events", map[string]any{"source": source, "time": now, "type": "demo_Door", "text": "The cabinet was opened"})
		}
		if n%8 == 4 {
			a.send("/alarm/alarms", map[string]any{"source": source, "time": now, "type": "demo_Vibration", "severity": "MINOR", "status": "ACTIVE", "text": "The vibration is high"})
			if err := a.countAlarms(device); err != nil {
				log.Print(err)
			}
		}
	}
}

func (a *agent) send(path string, body any) {
	if err := a.request(http.MethodPost, path, body, nil); err != nil {
		log.Print(err)
	}
}
