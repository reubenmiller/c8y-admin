package main

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tidwall/gjson"
)

// list is one of the lists which can be shown
type list int

const (
	devicesList list = iota
	deviceGroupsList
	smartGroupsList
	alarmsList
	eventsList
	operationsList
	bulkOperationsList
	registrationList

	softwareList
	softwareVersionsList
	firmwareList
	firmwareVersionsList
	configurationList
	profilesList
	filesList

	usersList
	deviceUsersList
	rolesList

	applicationsList
	tenantsList
	optionsList
	retentionList
	certificatesList
	featuresList
	auditList
	usageList
	usageByTenantList

	servicesList
	permissionsList
	listCount
)

// areas are the groups of lists, as in the applications of the web UI
var areas = []struct {
	title string
	lists []list
}{
	{"Devices", []list{devicesList, deviceGroupsList, smartGroupsList, alarmsList, eventsList, operationsList, bulkOperationsList, registrationList, servicesList}},
	{"Repository", []list{softwareList, softwareVersionsList, firmwareList, firmwareVersionsList, configurationList, profilesList, filesList}},
	{"Users", []list{usersList, deviceUsersList, rolesList, permissionsList}},
	{"Tenant", []list{applicationsList, tenantsList, optionsList, retentionList, certificatesList, featuresList, auditList, usageList, usageByTenantList}},
}

func (l list) area() int {
	for i, a := range areas {
		if slices.Contains(a.lists, l) {
			return i
		}
	}
	return 0
}

// listSpec describes a list. The lists of users and tenants with their groups, and the search of
// devices have more code, all others only need this
type listSpec struct {
	arg       string // to open it from the command line
	title     string
	noun      string
	cols      []string // the names of the columns. The first one is the title of a row
	hint      string   // what the search finds
	path, key string   // where the server has them. An empty key is an array
	doc       string   // the path of one row, or empty if the list has everything
	// typed is the type of managed objects, which the server can search
	typed string
	// in is what the list can be limited to, e.g. the alarms of one device
	in     string
	inFlag string // the parameter for it
	params url.Values
	// filter are the choices of the filter
	filter []formField
	row    func(doc gjson.Result) Row
	// tree shows the rows below the value of their first cell
	tree bool
	// right is the first column with numbers, which are at the right end. 0 is none
	right int
	// edits is the command which changes the JSON of a row
	edits string
}

const (
	anyValue  = ""
	openState = "ACTIVE,ACKNOWLEDGED"
	shortAck  = "ack"
)

func options(values ...string) []option {
	var list []option
	for _, value := range values {
		list = append(list, option{value: value, label: strings.ToLower(value)})
	}
	return list
}

// lastPeriods are the ones to choose from, up to now
var lastPeriods = []option{{"10m", "last 10 minutes"}, {"30m", "last 30 minutes"}, {"1h", "last hour"}, {"3h", "last 3 hours"},
	{"6h", "last 6 hours"}, {"12h", "last 12 hours"}, {"24h", "last 24 hours"}, {"168h", "last 7 days"}, {"720h", "last 30 days"}}

var timeField = formField{name: "since", label: "Time", kind: choiceField, options: append([]option{{anyValue, "any time"}}, lastPeriods...)}

// deviceTypeField is the type of the devices for which a package or configuration is made
var deviceTypeField = formField{name: "deviceType", label: "Device type", path: "c8y_Filter.type"}

var specs = map[list]*listSpec{
	devicesList: {arg: "devices", title: "Devices", noun: "device", cols: []string{"Device", "Type", "Active alarms"},
		hint: "name, type, serial number or id", in: "group", edits: "inventory",
		filter: []formField{
			{name: "group", label: "Group", kind: rowsField, from: deviceGroupsList},
			{name: "availability", label: "Availability", kind: choiceField, options: append([]option{{anyValue, "all"}}, options("AVAILABLE", "UNAVAILABLE", "MAINTENANCE")...)},
			{name: "alarms", label: "Active alarms", kind: choiceField, options: append([]option{{anyValue, "all"}}, options("critical", "major", "minor", "warning")...)},
			{name: "type", label: "Type", path: "type"},
		}},
	deviceGroupsList: {arg: "groups", title: "Groups", noun: "device group", cols: []string{"Group", "Type", "ID"},
		hint: "name, type or id", edits: "inventory"},
	smartGroupsList: {arg: "smart-groups", title: "Smart groups", noun: "smart group", cols: []string{"Smart group", "Query"},
		typed: "c8y_DynamicGroup", edits: "inventory", row: func(doc gjson.Result) Row {
			return Row{Title: text(doc, "name"), Cells: []string{text(doc, "c8y_DeviceQueryString")}}
		}},
	alarmsList: {arg: "alarms", title: "Alarms", noun: "alarm", cols: []string{"Alarm", "Device", "Severity", "Status", "Count", "Time"},
		hint: "text, type or device", path: "/alarm/alarms", key: "alarms", doc: "/alarm/alarms/", in: "device", inFlag: "source",
		filter: []formField{
			{name: "status", label: "Status", kind: choiceField, value: openState, options: append([]option{{openState, "open"}, {anyValue, "all"}}, options("ACTIVE", "ACKNOWLEDGED", "CLEARED")...)},
			{name: "severity", label: "Severity", kind: choiceField, options: append([]option{{anyValue, "all"}, {"CRITICAL,MAJOR", "critical and major"}}, options("CRITICAL", "MAJOR", "MINOR", "WARNING")...)},
			{name: "type", label: "Type", path: "type"}, timeField},
		row: func(doc gjson.Result) Row {
			count := text(doc, "count")
			if count == "1" {
				count = ""
			}
			status := strings.ToLower(text(doc, "status"))
			if status == "acknowledged" {
				status = shortAck // so that the column fits next to the panel
			}
			return Row{Title: text(doc, "text"), State: strings.ToLower(text(doc, "severity")), Source: source(doc), Time: when(doc, "time"),
				Cells: []string{sourceName(doc), strings.ToLower(text(doc, "severity")), status, count, ""}}
		}},
	eventsList: {arg: "events", title: "Events", noun: "event", cols: []string{"Event", "Device", "File", "Type", "Time"},
		hint: "text, type or device", path: "/event/events", key: "events", doc: "/event/events/", in: "device", inFlag: "source",
		filter: []formField{{name: "type", label: "Type", path: "type"}, timeField},
		row: func(doc gjson.Result) Row {
			file := "" // the size of the file, if the event has one
			if a, ok := eventFile(doc); ok {
				file = "yes"
				if a.size > 0 {
					file = fileSize(a.size)
				}
			}
			return Row{Title: text(doc, "text"), Source: source(doc), Time: when(doc, "time"), Cells: []string{sourceName(doc), file, text(doc, "type"), ""}}
		}},
	operationsList: {arg: "operations", title: "Operations", noun: "operation", cols: []string{"Operation", "Device", "Status", "Time"},
		hint: "text, status or device", path: "/devicecontrol/operations", key: "operations", doc: "/devicecontrol/operations/", in: "device", inFlag: "deviceId",
		params: url.Values{"revert": {"true"}},
		filter: []formField{{name: "status", label: "Status", kind: choiceField, options: append([]option{{anyValue, "all"}}, options("PENDING", "EXECUTING", "SUCCESSFUL", "FAILED")...)},
			{name: "since", label: "Time", kind: choiceField, value: "720h", options: lastPeriods}},
		row: func(doc gjson.Result) Row {
			name := text(doc, "deviceName")
			if name == "" {
				name = text(doc, "deviceId")
			}
			return Row{Title: operationTitle([]byte(doc.Raw)), State: strings.ToLower(text(doc, "status")), Source: text(doc, "deviceId"),
				Time: when(doc, "creationTime"), Cells: []string{name, strings.ToLower(text(doc, "status")), ""}}
		}},
	bulkOperationsList: {arg: "bulk-operations", title: "Bulk operations", noun: "bulk operation", cols: []string{"Bulk operation", "Group", "Status", "Done", "Start"},
		path: "/devicecontrol/bulkoperations", key: "bulkOperations", doc: "/devicecontrol/bulkoperations/",
		row: func(doc gjson.Result) Row {
			done := ""
			if all := doc.Get("progress.all").Int(); all > 0 {
				failed := doc.Get("progress.failed").Int()
				done = fmt.Sprintf("%d of %d", doc.Get("progress.successful").Int()+failed, all)
				if failed > 0 {
					done += fmt.Sprintf(", %d failed", failed)
				}
			}
			status := text(doc, "generalStatus")
			if status == "" {
				status = text(doc, "status")
			}
			return Row{Title: operationTitle([]byte(doc.Get("operationPrototype").Raw)), State: strings.ToLower(status), Time: when(doc, "startDate"),
				Cells: []string{text(doc, "groupId"), strings.ToLower(strings.ReplaceAll(status, "_", " ")), done, ""}}
		}},
	registrationList: {arg: "registration", title: "Registration", noun: "device request", cols: []string{"Device ID", "Status", "Type", "Created"},
		path: "/devicecontrol/newDeviceRequests", key: "newDeviceRequests", doc: "/devicecontrol/newDeviceRequests/",
		row: func(doc gjson.Result) Row {
			return Row{Title: text(doc, "id"), State: strings.ToLower(text(doc, "status")), Time: when(doc, "creationTime"),
				Cells: []string{strings.ToLower(strings.ReplaceAll(text(doc, "status"), "_", " ")), text(doc, "type"), ""}}
		}},
	servicesList: {arg: "services", title: "Services", noun: "service", cols: []string{"Service", "Type", "Status", "Actions", "Updated"},
		typed: "c8y_Service", edits: "inventory", in: "device",
		filter: []formField{{name: "status", label: "Status", path: "status"}, {name: "type", label: "Type", path: "serviceType"}},
		row: func(doc gjson.Result) Row {
			var actions []string
			for _, command := range serviceCommands([]byte(doc.Raw)) {
				actions = append(actions, strings.ToLower(commandName(command)))
			}
			return Row{Title: text(doc, "name"), State: strings.ToLower(text(doc, "status")), Time: when(doc, "lastUpdated"),
				Source: text(doc, "additionParents.references.0.managedObject.id"),
				Cells:  []string{text(doc, "serviceType"), strings.ToLower(text(doc, "status")), strings.Join(actions, ", "), ""}}
		}},

	softwareList: {arg: "software", title: "Software", noun: "software package", cols: []string{"Software", "Type", "Device type", "Description"},
		filter: []formField{{name: "type", label: "Type", path: "softwareType"}, deviceTypeField},
		typed:  "c8y_Software", edits: "inventory", row: repositoryRow},
	firmwareList: {arg: "firmware", title: "Firmware", noun: "firmware package", cols: []string{"Firmware", "Type", "Device type", "Description"},
		filter: []formField{deviceTypeField}, typed: "c8y_Firmware", edits: "inventory", row: repositoryRow},
	softwareVersionsList: {arg: "software-versions", title: "Software versions", noun: "software version", cols: []string{"Version", "Software", "Address", "Created"},
		typed: "c8y_SoftwareBinary", in: "software", edits: "inventory", row: versionRow},
	firmwareVersionsList: {arg: "firmware-versions", title: "Firmware versions", noun: "firmware version", cols: []string{"Version", "Firmware", "Address", "Created"},
		typed: "c8y_FirmwareBinary", in: "firmware", edits: "inventory", row: versionRow},
	configurationList: {arg: "configuration", title: "Configuration", noun: "configuration", cols: []string{"Configuration", "Type", "Device type", "Updated"},
		filter: []formField{{name: "type", label: "Type", path: "configurationType"}, {name: "deviceType", label: "Device type", path: "deviceType"}},
		typed:  "c8y_ConfigurationDump", edits: "inventory", row: func(doc gjson.Result) Row {
			return Row{Title: text(doc, "name"), Time: when(doc, "lastUpdated"), Cells: []string{text(doc, "configurationType"), text(doc, "deviceType"), ""}}
		}},
	profilesList: {arg: "device-profiles", title: "Device profiles", noun: "device profile", cols: []string{"Device profile", "Device type", "Updated"},
		filter: []formField{deviceTypeField}, typed: "c8y_Profile", edits: "inventory", row: func(doc gjson.Result) Row {
			return Row{Title: text(doc, "name"), Time: when(doc, "lastUpdated"), Cells: []string{text(doc, "c8y_Filter.type"), ""}}
		}},
	filesList: {arg: "files", title: "Files", noun: "file", cols: []string{"File", "Type", "Size", "Owner", "Updated"},
		path: "/inventory/binaries", key: "managedObjects", doc: "/inventory/managedObjects/",
		row: func(doc gjson.Result) Row {
			return Row{Title: text(doc, "name"), Time: when(doc, "lastUpdated"),
				Cells: []string{text(doc, "contentType"), fileSize(doc.Get("length").Int()), text(doc, "owner"), ""}}
		}},

	usersList: {arg: "users", title: "Users", noun: "user", cols: []string{"User", "Name", "Groups"},
		hint: "name, email or state", in: "group", edits: "users"},
	deviceUsersList: {arg: "device-users", title: "Device users", noun: "user", cols: []string{"User", "Name", "Groups"},
		hint: "name or state", in: "group", edits: "users"},
	rolesList: {arg: "roles", title: "Roles", noun: "role", cols: []string{"Role", "Permissions", "Description"},
		path: "/user/{tenant}/groups", key: "groups", doc: "/user/{tenant}/groups/",
		row: func(doc gjson.Result) Row {
			return Row{Title: text(doc, "name"), Cells: []string{strconv.Itoa(len(doc.Get("roles.references").Array())), text(doc, "description")}}
		}},
	permissionsList: {arg: "permissions", title: "Permissions", noun: "permission", cols: []string{"Permission"},
		path: "/user/roles", key: "roles", in: "role", row: func(doc gjson.Result) Row {
			if role := doc.Get("role"); role.Exists() {
				doc = role // a reference of a role
			}
			return Row{ID: text(doc, "id"), Title: text(doc, "id")}
		}},

	applicationsList: {arg: "applications", title: "Applications", noun: "application", cols: []string{"Application", "Type", "Availability", "Version", "Owner"},
		filter: []formField{{name: "type", label: "Type", kind: choiceField, options: append([]option{{anyValue, "all"}}, options("HOSTED", "MICROSERVICE", "EXTERNAL")...)},
			{name: "availability", label: "Availability", kind: choiceField, options: append([]option{{anyValue, "all"}}, options("MARKET", "PRIVATE", "SHARED")...)}},
		path: "/application/applications", key: "applications", doc: "/application/applications/",
		row: func(doc gjson.Result) Row {
			version := text(doc, "manifest.version")
			if version == "" {
				version = text(doc, "activeVersionId")
			}
			return Row{Title: text(doc, "name"), Cells: []string{strings.ToLower(text(doc, "type")), strings.ToLower(text(doc, "availability")), version, text(doc, "owner.tenant.id")}}
		}},
	tenantsList: {arg: "tenants", title: "Tenants", noun: "tenant", cols: []string{"Tenant", "Company", "Applications"},
		hint: "tenant, company, domain or state", in: "application", edits: "tenants"},
	optionsList: {arg: "options", title: "Options", noun: "tenant option", cols: []string{"Category and key", "Category", "Value"}, tree: true,
		hint: "category, key or value",
		path: "/tenant/options", key: "options", doc: "/tenant/options/",
		row: func(doc gjson.Result) Row {
			return Row{ID: text(doc, "category") + "/" + text(doc, "key"), Title: text(doc, "key"), Cells: []string{text(doc, "category"), text(doc, "value")}}
		}},
	retentionList: {arg: "retention", title: "Retention rules", noun: "retention rule", cols: []string{"Data", "Fragment", "Type", "Source", "Days"},
		path: "/retention/retentions", key: "retentionRules", doc: "/retention/retentions/",
		row: func(doc gjson.Result) Row {
			return Row{Title: strings.ToLower(text(doc, "dataType")), Cells: []string{text(doc, "fragmentType"), text(doc, "type"), text(doc, "source"), text(doc, "maximumAge")}}
		}},
	certificatesList: {arg: "certificates", title: "Certificates", noun: "certificate", cols: []string{"Certificate", "Status", "Registers devices", "Expires"},
		path: "/tenant/tenants/{tenant}/trusted-certificates", key: "certificates", doc: "/tenant/tenants/{tenant}/trusted-certificates/",
		row: func(doc gjson.Result) Row {
			register := "no"
			if doc.Get("autoRegistrationEnabled").Bool() {
				register = "yes"
			}
			return Row{ID: text(doc, "fingerprint"), Title: text(doc, "name"), State: strings.ToLower(text(doc, "status")),
				Cells: []string{strings.ToLower(text(doc, "status")), register, day(text(doc, "notAfter"))}}
		}},
	featuresList: {arg: "features", title: "Features", noun: "feature", cols: []string{"Feature", "Phase", "State", "From"},
		path: "/features", doc: "/features/", row: func(doc gjson.Result) Row {
			state := "disabled"
			if doc.Get("active").Bool() {
				state = "enabled"
			}
			return Row{ID: text(doc, "key"), Title: text(doc, "key"), State: state,
				Cells: []string{strings.ToLower(strings.ReplaceAll(text(doc, "phase"), "_", " ")), state, strings.ToLower(text(doc, "strategy"))}}
		}},
	auditList: {arg: "audit", title: "Audit log", noun: "audit record", cols: []string{"Activity", "User", "Type", "Time"},
		hint: "text, user or type", path: "/audit/auditRecords", key: "auditRecords", doc: "/audit/auditRecords/",
		filter: []formField{{name: "type", label: "Type", kind: choiceField, options: []option{{anyValue, "all"}, {"Alarm", "alarm"}, {"Application", "application"},
			{"Inventory", "inventory"}, {"Operation", "operation"}, {"Option", "option"}, {"Tenant", "tenant"}, {"TenantAuth", "login"}, {"User", "user"}}},
			{name: "user", label: "User", path: "user"}, timeField},
		row: func(doc gjson.Result) Row {
			title := text(doc, "activity")
			if more := text(doc, "text"); more != "" && more != title {
				title = strings.TrimPrefix(title+": "+more, ": ")
			}
			at := when(doc, "time")
			if at.IsZero() {
				at = when(doc, "creationTime")
			}
			return Row{Title: title, State: strings.ToLower(text(doc, "severity")), Time: at, Cells: []string{text(doc, "user"), text(doc, "type"), ""}}
		}},
	usageList: {arg: "usage", title: "Usage", noun: "period", cols: []string{"Day", "Requests", "From devices", "Devices", "Storage", "Written"},
		filter: []formField{periodField}, right: 1, row: usageRow},
	usageByTenantList: {arg: "usage-by-tenant", title: "Usage by tenant", noun: "tenant", cols: []string{"Tenant", "Company", "Requests", "Devices", "Storage", "Written"},
		filter: []formField{periodField}, right: 2, row: tenantUsageRow},
}

// drill are lists which are only useful for one device or package, so they are opened from there
func (l list) drill() bool {
	return l == servicesList || l == softwareVersionsList || l == firmwareVersionsList || l == permissionsList
}

func (l list) spec() *listSpec { return specs[l] }

// remote is true if the rows are read page by page, as there can be too many to load all of them
func (l list) remote() bool { return l != usersList && l != deviceUsersList && l != tenantsList }

// inventory is true for devices and device groups, which have their own columns
func (l list) inventory() bool { return l == devicesList || l == deviceGroupsList }

// searches is true if the server can search the text. Otherwise only the rows which were read are
// searched
func (l list) searches() bool { return l.inventory() || l.spec().typed != "" }

// grid is true if the list is only described by its listSpec
func (l list) grid() bool { return l.spec().row != nil }

func (l list) noun() string { return l.spec().noun }

// newest is true if the rows have an order in time, so the first ones are the newest
func (l list) newest() bool {
	return l == alarmsList || l == eventsList || l == operationsList || l == auditList
}

// pageSize is the number of rows for one request. Lists which the server can't search are short,
// except the ones of what happened
func (l list) pageSize() int {
	if l.searches() || l.newest() {
		return findSize
	}
	return 2000
}

// title of a row in a sentence
func quote(rows []Row, noun string) string {
	if len(rows) == 1 {
		return rows[0].Title
	}
	return plural(len(rows), noun)
}

func listByName(name string) (list, bool) {
	for l, spec := range specs {
		if spec.arg == name {
			return l, true
		}
	}
	return 0, false
}

// listNames are the lists which can be opened from the command line
func listNames() []string {
	var names []string
	for _, area := range areas {
		for _, l := range area.lists {
			if !l.drill() {
				names = append(names, l.spec().arg)
			}
		}
	}
	return names
}

// ---- rows ----

func text(doc gjson.Result, path string) string {
	return strings.TrimSpace(clean(doc.Get(path).String()))
}

func when(doc gjson.Result, path string) time.Time {
	at, _ := time.Parse(time.RFC3339, doc.Get(path).String())
	return at
}

func day(value string) string {
	at, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return value
	}
	return at.Local().Format("2006-01-02")
}

func source(doc gjson.Result) string { return text(doc, "source.id") }

func sourceName(doc gjson.Result) string {
	if name := text(doc, "source.name"); name != "" {
		return name
	}
	return source(doc)
}

func fileSize(bytes int64) string {
	size := float64(bytes)
	for _, unit := range []string{"B", "KB", "MB", "GB"} {
		if size < 1000 || unit == "GB" {
			if unit == "B" {
				return fmt.Sprintf("%d B", bytes)
			}
			return fmt.Sprintf("%.1f %s", size, unit)
		}
		size /= 1000
	}
	return ""
}

func repositoryRow(doc gjson.Result) Row {
	return Row{Title: text(doc, "name"), Cells: []string{text(doc, "softwareType"), text(doc, "c8y_Filter.type"), text(doc, "description")}}
}

func versionRow(doc gjson.Result) Row {
	row := Row{Time: when(doc, "creationTime")}
	for _, name := range []string{"c8y_Software", "c8y_Firmware"} {
		if part := doc.Get(name); part.Exists() {
			row.Title = text(part, "version")
			row.Cells = []string{text(doc, "additionParents.references.0.managedObject.name"), text(part, "url"), ""}
		}
	}
	return row
}

// makeRow converts one document of a list
func makeRow(l list, doc []byte) Row {
	if l.inventory() {
		return inventoryRow(l, doc)
	}
	parsed := gjson.ParseBytes(doc)
	row := l.spec().row(parsed)
	if row.ID == "" {
		row.ID = text(parsed, "id")
	}
	if row.Title == "" {
		row.Title = "(no name) " + row.ID
	}
	row.Doc = doc
	return row
}

// ---- requests ----

// request returns the path and the parameters for one page of a list
func (q Query) request(tenant string, now time.Time) (string, url.Values) {
	spec := q.List.spec()
	path := strings.ReplaceAll(spec.path, "{tenant}", url.PathEscape(tenant))
	params := url.Values{"pageSize": {strconv.Itoa(q.Size)}, "currentPage": {strconv.Itoa(q.Page)}}
	if spec.typed != "" {
		params.Set("query", q.String())
		params.Set("withParents", "true")
		return "/inventory/managedObjects", params
	}
	for name, values := range spec.params {
		params[name] = values
	}
	switch {
	case q.In == "":
	case q.List == permissionsList:
		path = "/user/" + url.PathEscape(tenant) + "/groups/" + url.PathEscape(q.In) + "/roles"
	case q.InFlag != "":
		params.Set(q.InFlag, q.In)
	default:
		params.Set(spec.inFlag, q.In)
		if q.List == alarmsList || q.List == eventsList {
			params.Set("withSourceAssets", "true")
			params.Set("withSourceDevices", "true")
		}
	}
	if q.List == auditList {
		// the newest first, which needs a range of time. Find checks if this is what comes
		params.Set("revert", "true")
		params.Set("dateFrom", "1970-01-01T00:00:00Z")
		params.Set("dateTo", now.Add(time.Hour).UTC().Format(time.RFC3339))
	}
	for name, value := range q.Filter {
		if value == anyValue {
			continue
		}
		if name == "since" {
			age, _ := time.ParseDuration(value)
			name, value = "dateFrom", now.Add(-age).UTC().Format(time.RFC3339)
		}
		params.Set(name, value)
	}
	return path, params
}

// docPath is the path of one row, or empty if there is none
func docPath(l list, tenant, id string) string {
	spec := l.spec()
	if spec.typed != "" {
		return "/inventory/managedObjects/" + url.PathEscape(id)
	}
	if spec.doc == "" {
		return ""
	}
	if l == optionsList {
		category, key, _ := strings.Cut(id, "/")
		id = url.PathEscape(category) + "/" + url.PathEscape(key)
	} else {
		id = url.PathEscape(id)
	}
	return strings.ReplaceAll(spec.doc, "{tenant}", url.PathEscape(tenant)) + id
}

// documents returns the rows of an answer. The list of permissions has references if it is of a role
func documents(l list, body []byte) [][]byte {
	parsed := gjson.ParseBytes(body)
	found := parsed
	key := l.spec().key
	if l.spec().typed != "" {
		key = "managedObjects"
	}
	if key != "" && !parsed.IsArray() {
		found = parsed.Get(key)
		if l == permissionsList && !found.Exists() {
			found = parsed.Get("references")
		}
	}
	var docs [][]byte
	for _, doc := range found.Array() {
		docs = append(docs, []byte(doc.Raw))
	}
	return docs
}
