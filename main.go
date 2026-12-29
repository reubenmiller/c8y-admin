// c8y-admin is a full-screen administration in the terminal, as an extension for go-c8y-cli:
//
//	go build -o bin/c8y-admin .
//	c8y extensions install .
//	c8y admin
package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/term"
	"github.com/reubenmiller/go-c8y-cli/pkg/extsdk"
	"github.com/spf13/cobra"
)

func run(cmd *cobra.Command, args []string) error {
	first := devicesList
	if len(args) > 0 {
		var ok bool
		if first, ok = listByName(args[0]); !ok || first.drill() {
			return fmt.Errorf("unknown list %q. Use one of: %s", args[0], strings.Join(listNames(), ", "))
		}
	}
	ext, err := extsdk.FromEnv()
	if err != nil {
		return err
	}
	if !term.IsTerminal(os.Stdin.Fd()) || !term.IsTerminal(os.Stdout.Fd()) {
		return errors.New("this command needs a terminal. Use the other commands of c8y in scripts")
	}
	backend, err := newTenantBackend(ext)
	if err != nil {
		return err
	}
	user := ext.Username
	if i := strings.LastIndex(user, "/"); i >= 0 {
		user = user[i+1:]
	}
	workers := userWorkers
	if _, ok := ext.Workers(); ok {
		workers = 0 // c8y reads the setting of the user
	}
	m := newModel(backend, Session{
		Host:    ext.Host,
		Tenant:  ext.Tenant,
		User:    user,
		Mode:    ext.Mode,
		Dry:     ext.DryRun(),
		Workers: workers,
	})
	m.list, m.last[first.area()] = first, first
	defer func() {
		if m.tempDir != "" {
			_ = os.RemoveAll(m.tempDir)
		}
	}()
	final, err := tea.NewProgram(m).Run()
	if err != nil {
		return err
	}
	if m, ok := final.(*model); ok {
		for _, line := range m.exitReport() {
			fmt.Fprintln(cmd.ErrOrStderr(), line)
		}
	}
	return nil
}

// version is set by the release build
var version = "dev"

func main() {
	root := extsdk.NewRootCommand("c8y-admin")
	root.Use = "c8y-admin [list]"
	root.Short = "Full-screen administration of devices, users and the tenant"
	root.Long = root.Short + "\n\nLists: " + strings.Join(listNames(), ", ")
	root.Args = cobra.MaximumNArgs(1)
	root.Version = version
	root.ValidArgs = listNames()
	root.RunE = run
	extsdk.Execute(root)
}
