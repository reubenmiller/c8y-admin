package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
)

// named adds the name of the device to alarms and events, as a tenant does
type named struct {
	devices *agent
	next    http.Handler
	mu      sync.Mutex
	names   map[string]string
}

func (n *named) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r.Header.Del("Accept-Encoding")
	recorder := httptest.NewRecorder()
	n.next.ServeHTTP(recorder, r)
	var doc map[string]any
	decoder := json.NewDecoder(recorder.Body)
	decoder.UseNumber()
	if recorder.Code != http.StatusOK || decoder.Decode(&doc) != nil {
		fail(w, recorder.Code, "The request was refused")
		return
	}
	n.add(doc)
	for _, list := range []string{"alarms", "events"} {
		items, _ := doc[list].([]any)
		for _, item := range items {
			if item, ok := item.(map[string]any); ok {
				n.add(item)
			}
		}
	}
	answer(w, http.StatusOK, doc)
}

func (n *named) add(item map[string]any) {
	source, _ := item["source"].(map[string]any)
	id, _ := source["id"].(string)
	if id == "" {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	name, ok := n.names[id]
	if !ok {
		var device struct{ Name string }
		_ = n.devices.request(http.MethodGet, "/inventory/managedObjects/"+id, nil, &device)
		name = device.Name
		n.names[id] = name
	}
	if name != "" {
		source["name"] = name
	}
}
