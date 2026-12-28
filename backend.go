package main

import (
	"bytes"
	"context"
	"os/exec"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/reubenmiller/go-c8y-cli/pkg/extsdk"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/pagination"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/usergroups"
	"github.com/reubenmiller/go-c8y/v2/pkg/c8y/api/users"
)

const (
	readTimeout = 60 * time.Second
	// devicePrefix is the start of the name of each device user
	devicePrefix = "device_"
)

// User is one row of the list
type User struct {
	ID       string
	UserName string
	Name     string
	Email    string
	Enabled  bool
}

// Group is a user group (a global role in the web UI)
type Group struct {
	ID   string
	Name string
}

// Backend reads from the tenant, and runs c8y for each change
type Backend interface {
	Users(devices bool) ([]User, error)
	Groups() ([]Group, error)
	// UserGroups returns the ids of the groups of one user
	UserGroups(userID string) ([]string, error)
	// Run runs one c8y command. The error has the messages of c8y
	Run(args []string) error
}

type tenantBackend struct {
	ext    *extsdk.Context
	client *api.Client
}

func newTenantBackend(ext *extsdk.Context) (*tenantBackend, error) {
	client, err := ext.Client()
	if err != nil {
		return nil, err
	}
	return &tenantBackend{ext: ext, client: client}, nil
}

func (b *tenantBackend) Users(devices bool) ([]User, error) {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	items, err := b.client.Users.ListAll(ctx, users.ListOptions{
		OnlyDevices:       devices,
		PaginationOptions: pagination.NewPaginationOptions(2000),
	}).Collect()
	if err != nil {
		return nil, extsdk.CheckError(err)
	}
	list := make([]User, 0, len(items))
	for _, item := range items {
		if strings.HasPrefix(item.Username(), devicePrefix) != devices {
			continue
		}
		list = append(list, User{
			ID:       item.ID(),
			UserName: clean(item.Username()),
			Name:     clean(strings.TrimSpace(item.FirstName() + " " + item.LastName())),
			Email:    clean(item.Email()),
			Enabled:  item.Enabled(),
		})
	}
	slices.SortFunc(list, func(a, b User) int {
		return strings.Compare(strings.ToLower(a.UserName), strings.ToLower(b.UserName))
	})
	return list, nil
}

func (b *tenantBackend) Groups() ([]Group, error) {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	items, err := b.client.UserGroups.ListAll(ctx, usergroups.ListOptions{
		PaginationOptions: pagination.NewPaginationOptions(2000),
	}).Collect()
	if err != nil {
		return nil, extsdk.CheckError(err)
	}
	list := make([]Group, 0, len(items))
	for _, item := range items {
		list = append(list, Group{ID: item.ID(), Name: item.Name()})
	}
	slices.SortFunc(list, func(a, b Group) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return list, nil
}

func (b *tenantBackend) UserGroups(userID string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	items, err := b.client.Users.ListAllGroupsWithUser(ctx, userID, users.ListGroupsWithUserOptions{
		PaginationOptions: pagination.NewPaginationOptions(2000),
	}).Collect()
	if err != nil {
		return nil, extsdk.CheckError(err)
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID())
	}
	return ids, nil
}

// Run does not use extsdk.Exec: a prompt of c8y opens the terminal by itself, which would
// break the screen. So the command runs without a terminal, and c8y fails instead of asking
func (b *tenantBackend) Run(args []string) error {
	if b.ext.Bin == "" {
		return extsdk.ErrNoC8yBin
	}
	var stderr bytes.Buffer
	cmd := exec.Command(b.ext.Bin, args...)
	cmd.Env = b.ext.Environ()
	cmd.Stderr = &stderr
	detachTerminal(cmd)
	if err := cmd.Run(); err != nil {
		return &commandError{messages: errorMessages(stderr.String()), err: err}
	}
	return nil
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
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, ansi.Strip(s))
}
