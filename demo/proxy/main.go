// proxy stands between the demo and the fake server:
//
//	proxy <target url> <delay>
//
// It waits before each request, as the answers of the fake server are much faster than the ones
// of a tenant. It also stores which tenant has which application, as the fake server does not,
// and simulates the devices: see agent.go,
// names.go and search.go. It also makes up the usage statistics: see usage.go.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: proxy <target url> <delay>")
	}
	target, err := url.Parse(strings.TrimSuffix(os.Args[1], "/"))
	if err != nil {
		log.Fatal(err)
	}
	delay, err := time.ParseDuration(os.Args[2])
	if err != nil {
		log.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	self := "http://" + listener.Addr().String()
	fmt.Printf("PROXY=%s\n", self)

	devices := &agent{target: target.String(), names: map[string]string{}, files: map[string]string{}, client: http.Client{Timeout: 10 * time.Second}}
	go devices.run()
	if os.Getenv("DEMO_LIVE") != "" {
		go devices.liveData()
	}
	subs := &subscriptions{target: target.String(), self: self, apps: map[string][]app{}}
	proxy := httputil.NewSingleHostReverseProxy(target)
	mux := http.NewServeMux()
	statistics := usage(devices)
	mux.Handle("GET /tenant/statistics", statistics)
	mux.Handle("GET /tenant/statistics/", statistics)
	mux.HandleFunc("GET /tenant/tenants/{tenant}/applications", subs.list)
	mux.HandleFunc("POST /tenant/tenants/{tenant}/applications", subs.add)
	mux.HandleFunc("DELETE /tenant/tenants/{tenant}/applications/{app}", subs.remove)
	mux.Handle("GET /inventory/managedObjects", strict(search(proxy)))
	// the fake server deletes the user
	mux.HandleFunc("DELETE /user/{tenant}/users/{user}/totpSecret/revoke", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	names := &named{devices: devices, next: proxy, names: map[string]string{}}
	mux.Handle("GET /alarm/", names)
	mux.Handle("GET /event/", names)
	mux.Handle("GET /event/events/{id}/binaries", proxy) // a file
	mux.HandleFunc("PUT /alarm/alarms/{id}", func(w http.ResponseWriter, r *http.Request) {
		proxy.ServeHTTP(w, r)
		var alarm struct{ Source struct{ ID string } }
		if err := devices.request(http.MethodGet, "/alarm/alarms/"+r.PathValue("id"), nil, &alarm); err == nil {
			if err := devices.countAlarms(alarm.Source.ID); err != nil {
				log.Print(err)
			}
		}
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// c8y sends users as links, and the fake server only knows links with its own address
		body, err := io.ReadAll(r.Body)
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		body = bytes.ReplaceAll(body, []byte(self), []byte(target.String()))
		r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		proxy.ServeHTTP(w, r)
	})
	log.Fatal(http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(delay)
		mux.ServeHTTP(w, r)
	})))
}

type app struct {
	id  string
	doc json.RawMessage
}

// subscriptions are the applications of each tenant
type subscriptions struct {
	target, self string
	mu           sync.Mutex
	apps         map[string][]app
}

func (s *subscriptions) reference(tenant string, a app) map[string]any {
	return map[string]any{
		"self":        fmt.Sprintf("%s/tenant/tenants/%s/applications/%s", s.self, tenant, a.id),
		"application": a.doc,
	}
}

func (s *subscriptions) list(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	references := []any{}
	// everything is on the first page
	if page := r.URL.Query().Get("currentPage"); page == "" || page == "1" {
		s.mu.Lock()
		for _, a := range s.apps[tenant] {
			references = append(references, s.reference(tenant, a))
		}
		s.mu.Unlock()
	}
	answer(w, http.StatusOK, map[string]any{
		"self":       s.self + r.URL.Path,
		"references": references,
		"statistics": map[string]any{"currentPage": 1, "pageSize": 2000},
	})
}

func (s *subscriptions) add(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	var body struct{ Application struct{ ID string } }
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, s.target+"/application/applications/"+url.PathEscape(body.Application.ID), nil)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	req.Header.Set("Authorization", r.Header.Get("Authorization"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()
	doc, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		fail(w, http.StatusNotFound, "Application not found")
		return
	}
	added := app{body.Application.ID, doc}
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.ContainsFunc(s.apps[tenant], func(a app) bool { return a.id == added.id }) {
		fail(w, http.StatusConflict, "Application is already assigned to the tenant")
		return
	}
	s.apps[tenant] = append(s.apps[tenant], added)
	answer(w, http.StatusCreated, s.reference(tenant, added))
}

func (s *subscriptions) remove(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.apps[tenant], func(a app) bool { return a.id == r.PathValue("app") })
	if i < 0 {
		fail(w, http.StatusNotFound, "Application is not assigned to the tenant")
		return
	}
	s.apps[tenant] = slices.Delete(s.apps[tenant], i, i+1)
	w.WriteHeader(http.StatusNoContent)
}

func answer(w http.ResponseWriter, status int, doc any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(doc)
}

func fail(w http.ResponseWriter, status int, message string) {
	answer(w, status, map[string]any{"error": "demo/error", "message": message})
}
