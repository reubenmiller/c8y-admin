package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/reubenmiller/go-c8y-cli/pkg/extsdk"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/alarms"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/binaries"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/core"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/devicegroups"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/devices"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/events/eventbinaries"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/operations"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/pagination"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/tenants"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/types"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/users"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/jsonmodels"
	"github.com/tidwall/gjson"
	"golang.org/x/sync/errgroup"
)

const (
	// findSize is the page size for devices. There can be many thousands, so the server searches,
	// and the next page is only read when it is needed
	findSize = 100
	// activityDays and activitySize limit the operations and alarms of a device
	activityDays = 30
	activitySize = 50
)

// Query asks for one page of a remote list
type Query struct {
	List   list
	Text   string            // words which must be in the name, type, serial number or id
	In     string            // id of a device group, device, software...
	InFlag string            // the parameter for In, if it is not the usual one
	Expr   string            // of a smart group
	Filter map[string]string // values of the filter of the list
	Page   int               // starts at 1
	Size   int
}

// searchFields are the fields which can have a word of the search
func (l list) searchFields() []string {
	switch l {
	case devicesList:
		return []string{"name", "type", "c8y_Hardware.serialNumber"}
	case softwareVersionsList:
		return []string{"c8y_Software.version"}
	case firmwareVersionsList:
		return []string{"c8y_Firmware.version"}
	}
	if l == deviceGroupsList {
		return []string{"name", "type"}
	}
	return []string{"name"}
}

// conditions returns the parts of the inventory query. All of them must match
func (q Query) conditions() []string {
	var parts []string
	if q.List == deviceGroupsList {
		parts = append(parts, "has("+devicegroups.FragmentIsDeviceGroup+")")
	}
	if typed := q.List.spec().typed; typed != "" {
		parts = append(parts, "type eq '"+typed+"'")
	}
	if q.In != "" {
		parts = append(parts, "bygroupid("+q.In+")")
	}
	if q.List == softwareVersionsList || q.List == firmwareVersionsList {
		parts = append(parts, "not(has(c8y_Patch))")
	}
	if q.Expr != "" {
		parts = append(parts, "("+q.Expr+")")
	}
	if value := q.Filter["availability"]; value != "" {
		parts = append(parts, "c8y_Availability.status eq '"+value+"'")
	}
	if value := q.Filter["alarms"]; value != "" {
		parts = append(parts, "c8y_ActiveAlarmsStatus."+value+" gt 0")
	}
	for _, f := range q.List.spec().filter {
		if value := q.Filter[f.name]; f.path != "" && value != "" {
			parts = append(parts, f.path+" eq '"+strings.ReplaceAll(value, "'", "''")+"'")
		}
	}
	for _, word := range strings.Fields(q.Text) {
		word = strings.ReplaceAll(word, "'", "''")
		fields := q.List.searchFields()
		for i, field := range fields {
			fields[i] = fmt.Sprintf("%s eq '*%s*'", field, word)
		}
		if strings.Trim(word, "0123456789") == "" {
			fields = append(fields, fmt.Sprintf("_id eq '%s'", word))
		}
		parts = append(parts, "("+strings.Join(fields, " or ")+")")
	}
	return parts
}

// String is the inventory query. Each word must match
func (q Query) String() string {
	order := "name"
	if q.List == softwareVersionsList || q.List == firmwareVersionsList {
		order = "creationTime.date desc"
	}
	parts := q.conditions()
	if len(parts) == 0 {
		return "$orderby=" + order
	}
	return "$filter=(" + strings.Join(parts, " and ") + ") $orderby=" + order
}

// smartQuery is the condition of a smart group, without the parts which only belong to a request
func smartQuery(query string) string {
	query, _, _ = strings.Cut(query, "$orderby=")
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(query), "$filter="))
}

// Item is an alarm or an operation of a device
type Item struct {
	ID       string
	Title    string
	Status   string
	Severity string // only alarms
	Time     time.Time
	Doc      []byte
	Value    string    // the last value of a series, or the version of a software
	Kind     string    // the type of a software
	Values   []float64 // the newest first
	// Fragment and Series of a series of measurements, as they are in the JSON
	Fragment, Series string
	Level            int // of a child device: 0 is directly below the device
}

// Activity is what happens on a device
type Activity struct {
	Alarms     []Item // which are not cleared, the newest first
	Operations []Item // the newest first
}

func (b *tenantBackend) Find(q Query) ([]Row, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	if q.List.isUsage() {
		rows, err := usageRows(func(path string, params url.Values) ([]byte, error) { return b.get(ctx, path, params) }, q, time.Now())
		return rows, false, err
	}
	if q.List.grid() {
		path, params := q.request(b.ext.Tenant, time.Now())
		if q.List == auditList && b.auditForward.Load() {
			params.Del("revert")
		}
		body, err := b.get(ctx, path, params)
		if err != nil {
			return nil, false, err
		}
		docs := documents(q.List, body)
		if q.List == auditList && q.Page == 1 && oldestFirst(docs) {
			// servers differ in what revert means for audit records, so the order is checked
			b.auditForward.Store(!b.auditForward.Load())
			if b.auditForward.Load() {
				params.Del("revert")
			} else {
				params.Set("revert", "true")
			}
			if body, err = b.get(ctx, path, params); err != nil {
				return nil, false, err
			}
			docs = documents(q.List, body)
		}
		rows := make([]Row, 0, len(docs))
		for _, doc := range docs {
			rows = append(rows, makeRow(q.List, doc))
		}
		if q.List == bulkOperationsList {
			b.nameGroups(ctx, rows)
		}
		return rows, len(docs) >= q.Size && q.List.spec().path != "/features", nil
	}
	page := pagination.PaginationOptions{PageSize: q.Size, CurrentPage: q.Page}
	var items []jsonmodels.ManagedObject
	var err error
	if q.List == deviceGroupsList {
		items, err = b.client.DeviceGroups.List(ctx, devicegroups.ListOptions{Query: q.String(), PaginationOptions: page}).Collect()
	} else {
		items, err = b.client.Devices.List(ctx, devices.ListOptions{Query: q.String(), PaginationOptions: page}).Collect()
	}
	if err != nil {
		return nil, false, extsdk.CheckError(err)
	}
	rows := make([]Row, 0, len(items))
	for _, item := range items {
		rows = append(rows, inventoryRow(q.List, item.Bytes()))
	}
	return rows, len(items) >= q.Size, nil
}

func oldestFirst(docs [][]byte) bool {
	if len(docs) < 2 {
		return false
	}
	return when(gjson.ParseBytes(docs[0]), "time").Before(when(gjson.ParseBytes(docs[len(docs)-1]), "time"))
}

// nameGroups shows the names of the groups instead of their ids, if they can be read
func (b *tenantBackend) nameGroups(ctx context.Context, rows []Row) {
	var ids []string
	for _, row := range rows {
		if id := row.Cells[0]; id != "" && !slices.Contains(ids, id) && len(ids) < 200 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	body, err := b.get(ctx, "/inventory/managedObjects", url.Values{"ids": {strings.Join(ids, ",")}, "pageSize": {strconv.Itoa(len(ids))}})
	if err != nil {
		return
	}
	names := map[string]string{}
	for _, doc := range gjson.GetBytes(body, "managedObjects").Array() {
		names[text(doc, "id")] = text(doc, "name")
	}
	for _, row := range rows {
		if name := names[row.Cells[0]]; name != "" {
			row.Cells[0] = name
		}
	}
}

// get reads a part of the API which has no own columns here
func (b *tenantBackend) get(ctx context.Context, path string, params url.Values) ([]byte, error) {
	result := b.client.Request(ctx, api.RequestOptions{Method: http.MethodGet, Path: path, Query: params})
	return result.Data.Bytes(), checkRead(result.Err)
}

func checkRead(err error) error {
	if core.IsNotFound(err) {
		return errGone
	}
	return extsdk.CheckError(err)
}

var severities = []string{"critical", "major", "minor", "warning"}

func inventoryRow(l list, doc []byte) Row {
	get := func(path string) string { return clean(gjson.GetBytes(doc, path).String()) }
	row := Row{ID: get("id"), Title: get("name"), Name: get("type"), Doc: doc}
	if row.Title == "" {
		row.Title = "(no name) " + row.ID
	}
	if l == deviceGroupsList {
		row.Name = strings.TrimPrefix(row.Name, "c8y_")
		return row
	}
	row.Extra = get("c8y_Hardware.serialNumber")
	row.State = strings.ToLower(get("c8y_Availability.status"))
	row.On = row.State == "available"
	for i, severity := range severities {
		row.Alarms[i] = int(gjson.GetBytes(doc, "c8y_ActiveAlarmsStatus."+severity).Int())
	}
	return row
}

// Doc returns the whole JSON of one row
func (b *tenantBackend) Doc(l list, id string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	switch l {
	case usersList, deviceUsersList:
		result := b.client.Users.Get(ctx, id, users.GetOptions{})
		return result.Data.Bytes(), checkRead(result.Err)
	case tenantsList:
		result := b.client.Tenants.Get(ctx, id, tenants.GetOptions{})
		return result.Data.Bytes(), checkRead(result.Err)
	case devicesList, deviceGroupsList:
		result := b.client.ManagedObjects.Get(ctx, id, devices.GetOptions{WithParents: true})
		return result.Data.Bytes(), checkRead(result.Err)
	}
	return b.get(ctx, docPath(l, b.ext.Tenant, id), nil)
}

// Measurements reads the newest measurements, but not the ones of the last days if there are none
// in the last day
func (b *tenantBackend) Measurements(device string) ([][]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	for _, days := range []int{1, activityDays} {
		body, err := b.get(ctx, "/measurement/measurements", url.Values{"source": {device}, "revert": {"true"}, "pageSize": {"500"},
			"dateFrom": {time.Now().AddDate(0, 0, -days).UTC().Format(time.RFC3339)}, "dateTo": {time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}})
		if err != nil {
			return nil, err
		}
		var docs [][]byte
		for _, doc := range gjson.GetBytes(body, "measurements").Array() {
			docs = append(docs, []byte(doc.Raw))
		}
		if len(docs) > 0 {
			return docs, nil
		}
	}
	return nil, nil
}

func (b *tenantBackend) Configurations(device string, types []string) (map[string][]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	found := make([][]byte, len(types))
	var tasks errgroup.Group
	tasks.SetLimit(maxReads)
	for i, name := range types {
		tasks.Go(func() error {
			// the newest is the first one. It has no file if the upload failed
			body, err := b.get(ctx, "/event/events", url.Values{"source": {device}, "type": {name}, "pageSize": {"5"}})
			for _, event := range gjson.GetBytes(body, "events").Array() {
				if found[i] == nil && event.Get("c8y_IsBinary").Exists() {
					found[i] = []byte(event.Raw)
				}
			}
			return err
		})
	}
	err := tasks.Wait()
	events := map[string][]byte{}
	for i, name := range types {
		if found[i] != nil {
			events[name] = found[i]
		}
	}
	return events, err
}

func (b *tenantBackend) File(event string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	result := b.client.Events.Binaries.Download(ctx, event, eventbinaries.DownloadOptions{})
	return readBinary(result.Data, result.Err)
}

func (b *tenantBackend) Binary(id string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	result := b.client.Binaries.Download(ctx, id, binaries.DownloadOptions{})
	return readBinary(result.Data, result.Err)
}

func readBinary(file core.BinaryResponse, err error) ([]byte, error) {
	if err != nil {
		return nil, checkRead(err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file.Reader(), fileLimit+1))
	if err == nil && len(data) > fileLimit {
		err = fmt.Errorf("it is larger than %s", fileSize(fileLimit))
	}
	return data, err
}

func (b *tenantBackend) Activity(device string) (Activity, error) {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	page := pagination.PaginationOptions{PageSize: activitySize}
	var activity Activity
	var tasks errgroup.Group
	tasks.Go(func() error {
		found, err := b.client.Alarms.List(ctx, alarms.ListOptions{
			Source:            device,
			Status:            []types.AlarmStatus{types.AlarmStatusActive, types.AlarmStatusAcknowledged},
			PaginationOptions: page,
		}).Collect()
		for _, a := range found {
			activity.Alarms = append(activity.Alarms, Item{ID: a.ID(), Title: clean(a.Text()), Status: string(a.Status()),
				Severity: string(a.Severity()), Time: a.Time(), Doc: a.Bytes()})
		}
		return extsdk.CheckError(err)
	})
	tasks.Go(func() error {
		found, err := b.client.Operations.List(ctx, operations.ListOptions{
			DeviceID: device, Revert: true, DateFrom: time.Now().AddDate(0, 0, -activityDays), PaginationOptions: page,
		}).Collect()
		for _, o := range found {
			activity.Operations = append(activity.Operations, operationItem(o))
		}
		return extsdk.CheckError(err)
	})
	err := tasks.Wait()
	return activity, err
}

func operationItem(o jsonmodels.Operation) Item {
	return Item{ID: o.ID(), Title: operationTitle(o.Bytes()), Status: string(o.Status()), Time: o.CreationTime(), Doc: o.Bytes()}
}

// operationTitle is the shell command, or the description, or the name of the fragment
func operationTitle(doc []byte) string {
	if command := gjson.GetBytes(doc, "c8y_Command.text"); command.Exists() {
		return clean("$ " + command.String())
	}
	if text := gjson.GetBytes(doc, "description").String(); text != "" {
		return clean(text)
	}
	return clean(operationFragment(doc))
}

// operationFragment is the first fragment which is not a common field of operations
func operationFragment(doc []byte) string {
	name := ""
	gjson.ParseBytes(doc).ForEach(func(key, _ gjson.Result) bool {
		switch key.String() {
		case "id", "self", "deviceId", "deviceName", "agentId", "status", "creationTime", "lastUpdated",
			"description", "failureReason", "bulkOperationId", "deviceExternalIDs", "delivery", "profileId", "profileName":
			return true
		}
		name = key.String()
		return false
	})
	return name
}

// Operations reads operations again, to follow their status
func (b *tenantBackend) Operations(ids []string) ([]Item, error) {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	items := make([]Item, len(ids))
	var tasks errgroup.Group
	tasks.SetLimit(maxReads)
	for i, id := range ids {
		tasks.Go(func() error {
			result := b.client.Operations.Get(ctx, id, operations.GetOptions{})
			if result.Err == nil {
				items[i] = operationItem(result.Data)
			}
			return extsdk.CheckError(result.Err)
		})
	}
	err := tasks.Wait()
	return items, err
}
