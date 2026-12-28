# c8y-admin: a full-screen list for user administration (trial)

A trial for [docs/proposals/tui.md](../../docs/proposals/tui.md): is a k9s-like screen quicker than typing commands or using the web UI? It may be thrown away.

It lists users, and changes their groups and their enabled state. Nothing else.

## Try it with sample data

```bash
extensions/c8y-admin/demo.sh
```

This needs Go and no tenant. It builds c8y and the fake server of this checkout, creates 200 users, and opens the screen in a temporary home folder. Your sessions, settings and extensions are not used. Everything is deleted at the end.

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
| `/` | filter by name, email or state, e.g. `/disabled`. Enter keeps the filter, escape clears it |
| `space`, `a` | mark a user, mark all shown users |
| `g` | groups of the marked users |
| `e`, `d` | enable, disable the marked users |
| `u` | switch between users and device users |
| `r`, `q` | reload, quit |

Without a mark, `g`, `e` and `d` use the user at the cursor. In the list of groups, type to filter, `space` to add or remove, and enter to see the commands.

## Rules

- Each change is first shown as c8y commands. Only `y` runs them. Escape and Ctrl+C never change anything. While commands run, they stop the next command, not the current one.
- The changes run through c8y, so the session mode and the activity log apply. The commands have `--force`, as the screen has asked already.
- If you set `defaults.confirm`, c8y always asks by itself. This is not possible inside the screen, so each change fails with a message.
- Users are read again after a change. A user who was not changed is listed as "not done" and stays marked, also when c8y stopped after 10 errors.
- The commands which were run are printed when the screen is closed.

## Limits

- One request for each user is needed for the groups, so only the visible rows and the next page are loaded. The filter does not find groups for this reason.
- Changes of groups run one after the other. Enabling and disabling uses 5 workers, unless you set your own number.
- Applications are missing. The fake server does not store which tenant has which application, so changes could not be tested.
- It was not tried with a tenant, on Windows, or with more than a few hundred users.

## Tests

```bash
go test .
```

```bash
./test-e2e.sh
```

The second one runs the real screen in a pseudo-terminal against the fake server, and checks the groups and states on the server.
