# c8y-admin: full-screen lists for administration (trial)

A trial for [docs/proposals/tui.md](../../docs/proposals/tui.md): is a k9s-like screen quicker than typing commands or using the web UI? It may be thrown away.

It has five lists:

- **Users** and **device users**: change their groups, enable and disable them.
- **Devices**: a page with details, alarms and operations, and shell commands, restarts and other operations for one or many devices.
- **Device groups**: show the devices of a group.
- **Tenants**: subscribe and unsubscribe applications. This needs the management tenant or an enterprise tenant.

The JSON of all of them can be shown, and edited in your own editor.

The panel at the right shows the details of the row at the cursor, or of all selected rows. Changes run in the background, so you can go on meanwhile, and `u` takes the last one back.

## Try it with sample data

```bash
extensions/c8y-admin/demo.sh
```

This needs Go and no tenant. It builds c8y and the fake server of this checkout, creates 200 users, 250 devices and 24 tenants, and opens the screen in a temporary home folder. Your sessions, settings and extensions are not used. Everything is deleted at the end.

- Each request waits 100 ms, to feel like a tenant. Change it with `--delay 300ms` or `--delay 0`.
- `--mode prod` starts it read-only. `--mode qual` does not allow removing users from groups.
- `--users 2000` and `--devices 1000` create more.
- The devices are simulated. They answer `echo`, `hostname`, `uname`, `uptime`, `date`, `df`, `free`, `ls` and `ps` with fixed texts, and nothing runs on your computer. Devices which are not available never answer.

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
| `1` to `5` | users, device users, devices, device groups, tenants. Each list keeps its search and selection |
| `/` | search by name, email, domain or state, e.g. `/disabled`. Devices and groups by name, type, serial number or ID. Enter keeps the search, escape clears it |
| `f` | show only the users in one group, or the tenants with one application |
| `space`, `a` | select a row, select all shown rows |
| `g` or enter | edit the groups or applications in the panel |
| `e`, `d` | enable, disable |
| `u` | undo the last change. Again for the one before |
| `c` | the changes of this session with their errors. `r` tries again, `x` stops, `c` shows the c8y commands |
| `r` | reload |
| `?`, `q` | help, quit |

Without a selection, the row at the cursor is used.

For devices and device groups:

| Key | |
|---|---|
| enter | the page of a device, or the devices of a group |
| `s` | send a shell command |
| `o` | send a shell command, a restart or your own JSON |
| `e` | edit the JSON |
| `v` | show the JSON. This works in all lists, and `e` edits it from there |

On the page of a device, `tab` or `1` to `4` go to another part, and enter shows a whole alarm or operation with its output.

### Read JSON

The JSON is a tree. Links to other objects, long lists and the entries of lists start folded, and a folded line shows what is inside.

| Key | |
|---|---|
| enter, `←`, `→` | fold and unfold. `←` also goes to the property around it |
| `z` | fold everything, again to unfold everything |
| `/` | filter. Enter keeps it, escape clears it |
| `-` | hide the property at the cursor. In a list, it is hidden in all entries |
| `+` | show only the property at the cursor |
| backspace | remove the last word of the filter |
| `y`, `p` | copy the value, or the path for `--select` |

The filter has words with spaces between them. `-` and `+` write into it too, so you always see why something is missing, and how many properties are shown.

| Word | Shows |
|---|---|
| `software` | properties with this in the name, and all they have |
| `c8y_*` | names which match as a whole |
| `=SN-48` | properties with this in the value |
| `.c8y_Hardware.model` | exactly this property. `.list[].url` is the one of all entries |
| `-url`, `-.type`, `-=null` | the same words with a minus hide |

For example, `software -url` shows the software list without the addresses. The filter and the folds stay for the next device, until you close the screen. Each kind of object has its own.

### Edit JSON

The JSON opens in the editor of `VISUAL` or `EDITOR`, otherwise in `vi`. An editor with a window must wait, e.g. `EDITOR="code --wait"`. Fields which only the server sets are left out.

With a filter in the JSON view, `e` only opens the properties which are shown, and `E` opens all. The hidden ones are put back before anything is compared or sent, as the server replaces a whole fragment. If it isn't clear where a hidden property belongs, nothing is sent and your text is kept, e.g. when you add, remove or move entries of a list with hidden properties. Removing a fragment only removes the part which was shown.

After you save and close it, a dialog shows what is different. Only the changed top-level fields are sent, and removed ones are sent as `null`. The dialog warns if somebody else changed the same fields while you were editing. A text which is not valid is kept, so you can open it again.

### Operations

The result opens when the operations are sent, and is updated for up to 10 minutes. You can close it and go on: a message appears at the end, and `c` shows the output again. An operation can't be undone.

The dialog warns if a device is not available, or does not list the operation as supported.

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
- Undo only takes back what was really changed. For JSON, it shows the differences first, like an edit.
- Keys which are pressed while the server searches for devices wait for the result, so they are never for a device of the last search.
- The own applications of a tenant are not shown, as they are not subscriptions.

## Limits

- One request for each user is needed for the groups, so only the visible rows and the next page are loaded. The search does not find groups for this reason. Use `f`.
- `f` for an application asks every tenant, as there is no single request for it.
- Changes of groups and applications are made for one user or tenant after the other. Enabling and disabling uses 5 workers, unless you set your own number.
- Devices are sorted by name and read 100 at a time, as there can be many thousands. `a` only selects the ones which are loaded.
- A device group shows its own devices, not the ones of its subgroups.
- The page of a device shows the operations of the last 30 days, at most 50.
- Devices can't be created, deleted or moved between groups here.
- The fake server can't search in several fields at once, and accepts invalid queries. The proxy of the demo does the search and rejects invalid queries, following the API documentation.
- The fake server does not store which tenant has which application. The proxy of the demo does it, so this part was tested against our own idea of the API, not against the one of Cumulocity.
- It was not tried with a tenant, on Windows, or with more than a few hundred users and devices.

## Tests

```bash
go test ./...
```

```bash
./test-e2e.sh
```

The second one runs the real screen in a pseudo-terminal against the fake server, and checks the result on the server. `SNAPSHOTS=<folder>` writes the screens with colors to files.
