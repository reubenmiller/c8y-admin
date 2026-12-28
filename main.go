// c8y-admin is a trial of a full-screen list for user administration, as an extension for
// go-c8y-cli:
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

func run(cmd *cobra.Command, _ []string) error {
	ext, err := extsdk.FromEnv()
	if err != nil {
		return err
	}
	if !term.IsTerminal(os.Stdin.Fd()) || !term.IsTerminal(os.Stdout.Fd()) {
		return errors.New("this command needs a terminal. Use 'c8y users' and 'c8y userreferences' in scripts")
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
	final, err := tea.NewProgram(newModel(backend, Session{
		Host:    ext.Host,
		Tenant:  ext.Tenant,
		User:    user,
		Mode:    ext.Mode,
		Dry:     ext.DryRun(),
		Workers: workers,
	})).Run()
	if err != nil {
		return err
	}
	// Leave the commands in the terminal if the user wanted to see them
	if m, ok := final.(*model); ok && m.showCommands && len(m.history) > 0 {
		fmt.Fprintln(cmd.ErrOrStderr(), "Commands which were run:")
		for _, line := range m.history {
			fmt.Fprintln(cmd.ErrOrStderr(), "  "+line)
		}
	}
	return nil
}

func main() {
	root := extsdk.NewRootCommand("c8y-admin")
	root.Short = "Full-screen user administration (trial)"
	root.Args = cobra.NoArgs
	root.RunE = run
	extsdk.Execute(root)
}
