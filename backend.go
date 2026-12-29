package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/reubenmiller/go-c8y-cli/pkg/extsdk"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/applications"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/pagination"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/tenants"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/usergroups"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/usergroups/groupusers"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/users"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/jsonmodels"
	"golang.org/x/sync/errgroup"
)

const (
	readTimeout = 60 * time.Second
	// devicePrefix is the start of the name of each device user
	devicePrefix = "device_"
)

// Row is one line of a list
type Row struct {
	ID    string
	Title string // user name, tenant id or name of the device
	Name  string // first and last name, company or type
	Extra string // email, domain or serial number
	On    bool   // enabled, active or available
	State string // e.g. the availability or severity, in lower case. Empty if it is not known
	Doc   []byte // the JSON

	Alarms [4]int    // of a device: number of active alarms, in the order of severities
	Cells  []string  // the columns after the title, for the lists which are only described by a listSpec
	Time   time.Time // is shown in the last column
	Source string    // id of the device
	Branch bool      // is not from the server, but has the rows of a tree below it
}

// Group is what rows can be in: a user group (a global role in the web UI) for users, and a
// subscribed application for tenants
type Group struct {
	ID   string
	Name string
	// SameName is true if there is another one with this name, so only the id is safe to use
	SameName bool

	// only for the filter of a list
	Flag  string // the parameter, if it is not the usual one
	Query string // an inventory query instead of an id
}

// Label is the name for the screen, with the id if the name is not enough
func (g Group) Label() string {
	if g.SameName {
		return clean(fmt.Sprintf("%s (%s)", g.Name, g.ID))
	}
	return clean(g.Name)
}

// Backend reads from the tenant, and runs c8y for each change
type Backend interface {
	Rows(l list) ([]Row, error)
	Groups(l list) ([]Group, error)
	// GroupsOf returns the ids of the groups of one row
	GroupsOf(l list, row string) ([]string, error)
	// RowsIn returns the ids of the rows in one group
	RowsIn(l list, group string) ([]string, error)
	// Find returns one page of a remote list, and if there can be more
	Find(q Query) ([]Row, bool, error)
	// Doc returns the JSON of one row, or errGone
	Doc(l list, id string) ([]byte, error)
	Activity(device string) (Activity, error)
	Operations(ids []string) ([]Item, error)
	// Measurements returns the last measurements of a device, the newest first
	Measurements(device string) ([][]byte, error)
	// Configurations returns the newest event with a file for each type of configuration
	Configurations(device string, types []string) (map[string][]byte, error)
	// File returns the file of an event
	File(event string) ([]byte, error)
	// Binary returns a file of the inventory
	Binary(id string) ([]byte, error)
	// Read returns the answer of any path of the API, or errGone
	Read(path string, params url.Values) ([]byte, error)
	// Command prepares a c8y command which uses the terminal itself
	Command(args ...string) (*exec.Cmd, error)
	// Run runs one c8y command with stdin, and returns its output. The error has the messages
	// of c8y. There can be an output and an error, if a part of the command failed
	Run(args []string, stdin string) (string, error)
}

// errGone is returned for something which does not exist
var errGone = errors.New("it does not exist (any more)")

type tenantBackend struct {
	ext    *extsdk.Context
	client *api.Client
	// auditForward is true if the server has the newest audit records first without revert
	auditForward atomic.Bool
}

func newTenantBackend(ext *extsdk.Context) (*tenantBackend, error) {
	client, err := ext.Client()
	if err != nil {
		return nil, err
	}
	return &tenantBackend{ext: ext, client: client}, nil
}

var allPages = pagination.NewPaginationOptions(2000)

// collect reads all pages, and converts each item. An item is left out if keep is false
func collect[T, R any](read func(ctx context.Context) *pagination.Iterator[T], convert func(T) (item R, keep bool)) ([]R, error) {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	items, err := read(ctx).Collect()
	if err != nil {
		return nil, extsdk.CheckError(err)
	}
	result := make([]R, 0, len(items))
	for _, item := range items {
		if r, keep := convert(item); keep {
			result = append(result, r)
		}
	}
	return result, nil
}

func (b *tenantBackend) Rows(l list) ([]Row, error) {
	var rows []Row
	var err error
	if l == tenantsList {
		rows, err = collect(func(ctx context.Context) *pagination.Iterator[jsonmodels.Tenant] {
			return b.client.Tenants.ListAll(ctx, tenants.ListOptions{PaginationOptions: allPages})
		}, func(t jsonmodels.Tenant) (Row, bool) {
			return Row{
				ID:    t.ID(),
				Title: clean(t.ID()),
				Name:  clean(t.Company()),
				Extra: clean(t.Domain()),
				On:    t.Get("status").String() == "ACTIVE",
			}, true
		})
	} else {
		rows, err = collect(func(ctx context.Context) *pagination.Iterator[jsonmodels.User] {
			return b.client.Users.ListAll(ctx, users.ListOptions{OnlyDevices: l == deviceUsersList, PaginationOptions: allPages})
		}, func(u jsonmodels.User) (Row, bool) {
			return Row{
				ID:    u.ID(),
				Title: clean(u.Username()),
				Name:  clean(strings.TrimSpace(u.FirstName() + " " + u.LastName())),
				Extra: clean(u.Email()),
				On:    u.Enabled(),
			}, strings.HasPrefix(u.Username(), devicePrefix) == (l == deviceUsersList)
		})
	}
	slices.SortFunc(rows, func(a, b Row) int {
		return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
	})
	return rows, err
}

func (b *tenantBackend) Groups(l list) ([]Group, error) {
	var groups []Group
	var err error
	if l == tenantsList {
		groups, err = collect(func(ctx context.Context) *pagination.Iterator[jsonmodels.Application] {
			return b.client.Applications.ListAll(ctx, applications.ListOptions{PaginationOptions: allPages})
		}, func(a jsonmodels.Application) (Group, bool) { return Group{ID: a.ID(), Name: a.Name()}, true })
	} else {
		groups, err = collect(func(ctx context.Context) *pagination.Iterator[jsonmodels.UserGroup] {
			return b.client.UserGroups.ListAll(ctx, usergroups.ListOptions{PaginationOptions: allPages})
		}, func(g jsonmodels.UserGroup) (Group, bool) { return Group{ID: g.ID(), Name: g.Name()}, true })
	}
	count := map[string]int{}
	for _, g := range groups {
		count[strings.ToLower(g.Name)]++
	}
	for i := range groups {
		groups[i].SameName = count[strings.ToLower(groups[i].Name)] > 1
	}
	slices.SortFunc(groups, func(a, b Group) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return groups, err
}

func (b *tenantBackend) GroupsOf(l list, row string) ([]string, error) {
	if l == tenantsList {
		return collect(func(ctx context.Context) *pagination.Iterator[jsonmodels.ApplicationReference] {
			return b.client.Tenants.ListAllApplicationReferences(ctx, row, tenants.ListApplicationReferencesOptions{PaginationOptions: allPages})
		}, func(ref jsonmodels.ApplicationReference) (string, bool) {
			// The own applications of a tenant are references too, but not subscriptions
			app := ref.Application()
			return app.ID(), app.OwnerTenantID() != row
		})
	}
	return collect(func(ctx context.Context) *pagination.Iterator[jsonmodels.UserGroup] {
		return b.client.Users.ListAllGroupsWithUser(ctx, row, users.ListGroupsWithUserOptions{PaginationOptions: allPages})
	}, func(g jsonmodels.UserGroup) (string, bool) { return g.ID(), true })
}

func (b *tenantBackend) RowsIn(l list, group string) ([]string, error) {
	if l != tenantsList {
		return collect(func(ctx context.Context) *pagination.Iterator[jsonmodels.User] {
			return b.client.UserGroups.Users.ListAll(ctx, group, groupusers.ListOptions{PaginationOptions: allPages})
		}, func(u jsonmodels.User) (string, bool) { return u.ID(), true })
	}
	// There is no request for the tenants of an application, so ask each tenant
	rows, err := b.Rows(l)
	if err != nil {
		return nil, err
	}
	found := make([]bool, len(rows))
	var tasks errgroup.Group
	tasks.SetLimit(maxReads)
	for i, row := range rows {
		tasks.Go(func() error {
			ids, err := b.GroupsOf(l, row.ID)
			found[i] = slices.Contains(ids, group)
			return err
		})
	}
	if err := tasks.Wait(); err != nil {
		return nil, err
	}
	var ids []string
	for i, row := range rows {
		if found[i] {
			ids = append(ids, row.ID)
		}
	}
	return ids, nil
}

func (b *tenantBackend) Read(path string, params url.Values) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	return b.get(ctx, path, params)
}

func (b *tenantBackend) Command(args ...string) (*exec.Cmd, error) {
	if b.ext.Bin == "" {
		return nil, extsdk.ErrNoC8yBin
	}
	cmd := exec.Command(b.ext.Bin, args...)
	cmd.Env = b.ext.Environ()
	return cmd, nil
}

// Run does not use extsdk.Exec: a prompt of c8y opens the terminal by itself, which would
// break the screen. So the command runs without a terminal, and c8y fails instead of asking
func (b *tenantBackend) Run(args []string, stdin string) (string, error) {
	if b.ext.Bin == "" {
		return "", extsdk.ErrNoC8yBin
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(b.ext.Bin, args...)
	cmd.Env = b.ext.Environ()
	if stdin != "" {
		// not an empty reader: c8y reads a pipe without lines as "nothing to do"
		cmd.Stdin = strings.NewReader(stdin)
	}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	detachTerminal(cmd)
	if err := cmd.Run(); err != nil {
		return stdout.String(), &commandError{messages: errorMessages(stderr.String()), err: err}
	}
	return stdout.String(), nil
}

type commandError struct {
	messages []string
	err      error
}

func (e *commandError) Error() string {
	if len(e.messages) == 0 {
		return e.err.Error()
	}
	return strings.Join(e.messages, "\n")
}

func (e *commandError) Unwrap() error { return e.err }

// errorMessages returns the errors in the log output of c8y, without time and level
func errorMessages(stderr string) []string {
	var found []string
	last := ""
	for line := range strings.Lines(ansi.Strip(stderr)) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		last = line
		if _, msg, ok := strings.Cut(line, "ERROR\t"); ok {
			msg = strings.TrimPrefix(strings.TrimPrefix(msg, "commandError: "), "serverError: ")
			found = append(found, clean(msg))
		}
	}
	if len(found) == 0 && last != "" {
		found = append(found, clean(last))
	}
	return found
}

// clean removes everything from a value of the tenant which could control the terminal
func clean(s string) string {
	// words of two lines must not become one word
	s = strings.NewReplacer("\r\n", " ", "\n", " ", "\t", " ").Replace(s)
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, ansi.Strip(s))
}
