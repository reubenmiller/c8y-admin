# c8y-admin: full-screen lists for administration (trial)

A trial for [docs/proposals/tui.md](../../docs/proposals/tui.md): is a k9s-like screen quicker than typing commands or using the web UI? It may be thrown away.

It has three lists, and nothing else:

- **Users** and **device users**: change their groups, enable and disable them.
- **Tenants**: subscribe and unsubscribe applications. This needs the management tenant or an enterprise tenant.

The panel at the right shows the details and groups of the row at the cursor, or of all selected rows. Changes run in the background, so you can go on meanwhile, and `u` takes the last one back.

## Try it with sample data

```bash
extensions/c8y-admin/demo.sh
```

This needs Go and no tenant. It builds c8y and the fake server of this checkout, creates 200 users and 24 tenants, and opens the screen in a temporary home folder. Your sessions, settings and extensions are not used. Everything is deleted at the end.

- Each request waits 100 ms, to feel like a tenant. Change it with `--delay 300ms` or `--delay 0`.
- `--mode prod` starts it read-only. `--mode qual` does not allow removing users from groups.
- `--users 2000` creates more users.

## Use it with your own session

It works with c8y v2.60.0 and the v3 beta. An extension is shared by both. Activate a session with `set-session` first, then:

```bash
cd extensions/c8y-admin && GOWORK=off go build -o bin/c8y-admin . && c8y extensions install .
```

```bash
c8y --sessionMode prod admin
```

This starts it read-only. Without `--sessionMode prod` it uses the mode of the session. The installed extension points to this folder, so build again after a change. To remove it:

```bash
c8y extensions delete admin
```

## Keys

| Key | |
|---|---|
| `1`, `2`, `3` | users, device users, tenants. Each list keeps its search and selection |
| `/` | search by name, email, domain or state, e.g. `/disabled`. Enter keeps the search, escape clears it |
| `f` | show only the users in one group, or the tenants with one application |
| `space`, `a` | select a row, select all shown rows |
| `g` or enter | edit the groups or applications in the panel |
| `e`, `d` | enable, disable |
| `u` | undo the last change. Again for the one before |
| `c` | the changes of this session with their errors. `r` tries again, `x` stops, `c` shows the c8y commands |
| `r` | reload |
| `?`, `q` | help, quit |

Without a selection, the row at the cursor is used.

In the panel, type to filter, `space` to add or remove, and enter to review. Escape goes back one step: the filter, the chosen changes, then the list.

Each change is shown in a dialog first. `y` makes it, escape and enter cancel, and `c` shows the c8y commands. If the commands were left on, they are also printed when the screen is closed.

The mouse works for everything on the screen: tabs, rows, the first column to select, groups, buttons, the keys at the bottom, and the wheel. To select text for copying, hold Shift (Option in iTerm2, Fn in the macOS Terminal).

The colors follow a dark or light terminal. With less than 96 columns, the panel opens in place of the list.

## Rules

- Only `y` or the Apply button in the dialog changes something. This is also true for undo.
- Leaving waits for the command which runs, starts no further one, and prints what was not done. A second Ctrl+C leaves at once.
- Changes run one after the other. A row which is being changed can't be changed again until the result is known.
- The changes run through c8y, so the session mode and the activity log apply. The commands have `--force`, as the screen has asked already.
- If you set `defaults.confirm`, c8y always asks by itself. This is not possible inside the screen, so each change fails with a message.
- Everything is read again after a change, and compared with what was asked for. What was not changed is shown as an error, also when c8y stopped after 10 errors.
- Undo only takes back what was really changed.
- The own applications of a tenant are not shown, as they are not subscriptions.

## Limits

- One request for each user is needed for the groups, so only the visible rows and the next page are loaded. The search does not find groups for this reason. Use `f`.
- `f` for an application asks every tenant, as there is no single request for it.
- Changes of groups and applications are made for one user or tenant after the other. Enabling and disabling uses 5 workers, unless you set your own number.
- The fake server does not store which tenant has which application. The proxy of the demo does it, so this part was tested against our own idea of the API, not against the one of Cumulocity.
- It was not tried with a tenant, on Windows, or with more than a few hundred users.

## Tests

```bash
go test .
```

```bash
./test-e2e.sh
```

The second one runs the real screen in a pseudo-terminal against the fake server, and checks the groups, states and applications on the server. `SNAPSHOTS=<folder>` writes the screens with colors to files.
