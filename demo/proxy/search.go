package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Tenants know "or" in queries, and wildcards which ignore the case. The fake server does not, so
// search answers queries with a group like (name eq '*a*' or type eq '*a*'). It also compares
// numbers, which the fake server only does for text

var (
	term    = `[\w.]+ eq '(?:[^']|'')*'`
	orGroup = regexp.MustCompile(`\(` + term + `(?: or ` + term + `)+\)`)
	number  = regexp.MustCompile(`([\w.]+) gt (\d+)`)
	oneTerm = regexp.MustCompile(`([\w.]+) eq '((?:[^']|'')*)'`)
)

func search(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		values := r.URL.Query()
		name := "query"
		if values.Get(name) == "" {
			name = "q"
		}
		groups := orGroup.FindAllString(values.Get(name), -1)
		numbers := number.FindAllStringSubmatch(values.Get(name), -1)
		if r.Method != http.MethodGet || len(groups)+len(numbers) == 0 {
			next.ServeHTTP(w, r)
			return
		}
		param := func(name string, other int) int {
			if n, err := strconv.Atoi(values.Get(name)); err == nil && n > 0 {
				return n
			}
			return other
		}
		size, page := param("pageSize", 5), param("currentPage", 1)
		values.Set(name, number.ReplaceAllString(orGroup.ReplaceAllString(values.Get(name), "name eq '*'"), "name eq '*'"))
		values.Set("pageSize", "2000")
		values.Set("currentPage", "1")
		all := r.Clone(r.Context())
		all.URL = &url.URL{Path: r.URL.Path, RawQuery: values.Encode()}
		all.Header.Del("Accept-Encoding")
		recorder := httptest.NewRecorder()
		next.ServeHTTP(recorder, all)
		var found struct {
			ManagedObjects []map[string]any `json:"managedObjects"`
		}
		if recorder.Code != http.StatusOK || json.Unmarshal(recorder.Body.Bytes(), &found) != nil {
			fail(w, http.StatusBadGateway, recorder.Body.String())
			return
		}
		matching := []map[string]any{}
		for _, object := range found.ManagedObjects {
			if matches(object, groups) && greater(object, numbers) {
				matching = append(matching, object)
			}
		}
		from := min(len(matching), (page-1)*size)
		answer(w, http.StatusOK, map[string]any{
			"managedObjects": matching[from:min(len(matching), from+size)],
			"statistics":     map[string]any{"currentPage": page, "pageSize": size},
		})
	})
}

// matches is true if the object has one of the values of each group
func matches(object map[string]any, groups []string) bool {
	for _, group := range groups {
		ok := false
		for _, part := range oneTerm.FindAllStringSubmatch(group, -1) {
			ok = ok || like(strings.ReplaceAll(part[2], "''", "'"), value(object, part[1]))
		}
		if !ok {
			return false
		}
	}
	return true
}

// greater is true if all the numbers are greater than their limit
func greater(object map[string]any, terms [][]string) bool {
	for _, term := range terms {
		limit, _ := strconv.ParseFloat(term[2], 64)
		if n, ok := find(object, term[1]).(float64); !ok || n <= limit {
			return false
		}
	}
	return true
}

func value(object map[string]any, path string) string {
	text, _ := find(object, path).(string)
	return text
}

func find(object map[string]any, path string) any {
	if path == "_id" {
		path = "id"
	}
	var current any = object
	for name := range strings.SplitSeq(path, ".") {
		fields, _ := current.(map[string]any)
		current = fields[name]
	}
	return current
}

func like(pattern, text string) bool {
	if !strings.Contains(pattern, "*") {
		return pattern == text
	}
	expression := "(?is)^" + strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*") + "$"
	return regexp.MustCompile(expression).MatchString(text)
}
