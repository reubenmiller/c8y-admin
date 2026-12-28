package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/reubenmiller/go-c8y-cli/pkg/extsdk"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/alarms"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/devicegroups"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/devices"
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

// Query asks for one page of devices or device groups
type Query struct {
	List list
	Text string // words which must be in the name, type, serial number or id
	In   string // id of a device group
	Page int    // starts at 1
	Size int
}

// String is the inventory query. Each word must match
func (q Query) String() string {
	var parts []string
	if q.List == deviceGroupsList {
		parts = append(parts, "has("+devicegroups.FragmentIsDeviceGroup+")")
	}
	if q.In != "" {
		parts = append(parts, "bygroupid("+q.In+")")
	}
	for _, word := range strings.Fields(q.Text) {
		word = strings.ReplaceAll(word, "'", "''")
		fields := []string{"name", "type"}
		if q.List == devicesList {
			fields = append(fields, "c8y_Hardware.serialNumber")
		}
		for i, field := range fields {
			fields[i] = fmt.Sprintf("%s eq '*%s*'", field, word)
		}
		if strings.Trim(word, "0123456789") == "" {
			fields = append(fields, fmt.Sprintf("_id eq '%s'", word))
		}
		parts = append(parts, "("+strings.Join(fields, " or ")+")")
	}
	if len(parts) == 0 {
		return "$orderby=name"
	}
	return "$filter=(" + strings.Join(parts, " and ") + ") $orderby=name"
}

// Item is an alarm or an operation of a device
type Item struct {
	ID       string
	Title    string
	Status   string
	Severity string // only alarms
	Time     time.Time
	Doc      []byte
}

// Activity is what happens on a device
type Activity struct {
	Alarms     []Item // which are not cleared, the newest first
	Operations []Item // the newest first
}

func (b *tenantBackend) Find(q Query) ([]Row, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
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
		return result.Data.Bytes(), extsdk.CheckError(result.Err)
	case tenantsList:
		result := b.client.Tenants.Get(ctx, id, tenants.GetOptions{})
		return result.Data.Bytes(), extsdk.CheckError(result.Err)
	default:
		result := b.client.ManagedObjects.Get(ctx, id, devices.GetOptions{WithParents: true})
		return result.Data.Bytes(), extsdk.CheckError(result.Err)
	}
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
			"description", "failureReason", "bulkOperationId", "deviceExternalIDs", "delivery":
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
