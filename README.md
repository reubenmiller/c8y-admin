# c8y-admin

A full-screen administration for Cumulocity in the terminal, as an extension for [go-c8y-cli](https://github.com/reubenmiller/go-c8y-cli).

It covers what is used most in Device management and Administration of the web UI:

| Area | Lists | What you can do |
|---|---|---|
| Devices | devices | shell command, restart, install and remove software, firmware, configuration, device profile, your own operation, add to a group, availability interval, edit, delete |
| | groups, smart groups | open their devices, create, edit, delete, send a bulk operation to a group, save the filter of the devices as a smart group |
| | the page of a device | charts of measurements, log files, configurations, remote access with SSH, child devices as a tree, external IDs |
| | alarms, events | acknowledge, clear, set active again, change the severity, delete events, show, save and attach files |
| | operations, bulk operations | cancel, send again, see the progress |
| | services of a device | start, stop, restart and own commands, edit, delete |
| | registration | register several devices at once, accept, delete |
| Repository | software, firmware and their versions, configuration, device profiles, files | create, upload, show, save, edit, delete. Put a device profile together from the lists, and send it to devices |
| Users | users, device users | create, change groups, enable, disable, reset the password, delete |
| | roles (global) | create, add and remove permissions, delete |
| Tenant | applications | subscribe microservices to this tenant, delete |
| | tenants | create, applications, suspend, activate, delete. This needs the management tenant or an enterprise tenant |
| | options, retention rules, certificates, features | create, change, enable, disable, delete |
| | audit log | search and filter |
| | usage, usage by tenant | requests, devices, storage and written data for each day and each tenant |

Everything works for one row or many. The JSON of all rows can be shown, and most of it edited in your own editor, also for several devices at once.

The panel at the right shows the details of the row at the cursor, or of all selected rows. Changes run in the background, so you can go on meanwhile, and `u` takes the last one back where that is possible.

## Try it with sample data

```bash
./demo.sh
```

This needs Go and no tenant. It builds c8y and the fake server (their versions are in [demo/tools/go.mod](demo/tools/go.mod)), creates 200 users, 250 devices and 24 tenants, and opens the screen in a temporary home folder. Your sessions, settings and extensions are not used. Everything is deleted at the end.

- Each request waits 100 ms, to feel like a tenant. Change it with `--delay 300ms` or `--delay 0`.
- `--mode prod` starts it read-only. `--mode qual` does not allow deleting anything, or removing users from groups.
- `--list alarms` opens another list first.
- New measurements, events and alarms come in every few seconds.
- `--users 2000` and `--devices 1000` create more.
- The devices are simulated. They install software and firmware in their JSON, and answer `echo`, `hostname`, `uname`, `uptime`, `date`, `df`, `free`, `ls` and `ps` with fixed texts, send and take configurations, and nothing runs on your computer. Devices which are not available never answer.

## Use it with your own session

It works with c8y v2.60.0 and the v3 beta. An extension is shared by both.

```bash
c8y extensions install reubenmiller/c8y-admin
```

Activate a session with `set-session` first. It is a good idea to start read-only:

```bash
c8y --sessionMode prod admin
```

`c8y admin alarms` opens a list directly. Without `--sessionMode prod` it uses the mode of the session. `c8y admin --version` shows the installed version. To update or remove it:

```bash
c8y extensions update admin
```

```bash
c8y extensions delete admin
```

### Build it yourself

```bash
go build -o bin/c8y-admin . && c8y extensions install .
```

The installed extension then points to this folder, so build again after a change.

## Keys

| Key | |
|---|---|
| `x` | everything which can be done with the row or the selection. Press the key of an action, or choose it with enter. `/` filters the actions |
| `:` | go to a list: type a part of its name |
| `1` to `4` | devices, repository, users, tenant. Each opens the list you used last |
| `tab`, `←`, `→` | next and previous list |
| `/` | search. Enter keeps it, escape clears it |
| `f` | filter, e.g. alarms by severity, or software by type. `←` and `→` choose a type of the loaded rows, and `*` is a wildcard |
| enter | open the row: the page of a device, the devices of a group, the versions of a software, the permissions of a role |
| `space`, `a`, `A` | select a row, all loaded rows, all matches on the server |
| `e` | edit the JSON or the value. For users, applications, certificates and features: enable |
| `n` | new |
| `D` | delete |
| `v` | show the JSON |
| `u` | undo the last change. Again for the one before |
| `c` | the changes of this session with their errors. `r` tries again, `x` stops, `c` shows the c8y commands |
| `r` | reload |
| `?`, `q` | help for this list, quit |

Without a selection, the row at the cursor is used. The most important keys of a list are at the bottom, and the menu of `x` shows the key of each action:

| List | Keys |
|---|---|
| Devices | `s` shell command, `o` operation, `+` add to a group, `-` remove from a group |
| Groups | `o` bulk operation |
| Services | `s` start, stop, restart or what else the service offers, `g` go to the device |
| Alarms | `m` acknowledge, `l` clear, `g` go to the device |
| Operations | `l` cancel, `t` send again, `g` go to the device |
| Registration | `m` accept |
| Events, files | `p` show the file, `w` save it. "Attach a file" is in the menu |
| Device profiles | `n` new, `+` add software, `-` remove an entry, `p` send to devices. Firmware and configurations are in the menu |
| Usage | `f` period |
| Users | `g` groups, `e` enable, `d` disable |
| Tenants | `g` applications |
| Options | a tree by category. Enter, `h` and `l` fold and unfold a category, `z` all of them. An action on a category is for all options in it |

On the page of a device, `tab` or `1` to `0` go to another part, `v` opens the JSON, enter shows a whole entry, and `L` opens the part as a list where you can select.

- The operations of a device are always at the bottom of its page, and new ones appear by themselves. `O` hides them. A terminal with less than 20 lines has no space for them.
- In the software, `/` filters by name, version and type. `f` goes to the next type, and `F` to the one before. You can also click on a type. Escape removes the filter.

### Configuration of a device

The part "Configuration" lists the types of `c8y_SupportedConfigurations`, which one is installed, and when the file was last read from the device.

| Key | |
|---|---|
| `g` | get the file from the device. It is stored in an event |
| enter | show the file |
| `e` | edit the file which was read last, and send it back |
| `p` | send a configuration of the repository with the same type |
| `i` | send a file of this computer |

`e` and `i` store the file in the repository first, as the device downloads it from there. It stays there until you delete it. The dialog warns if another file was installed after the last `g`. It does not notice changes which were made on the device itself, so use `g` first if you are not sure.

### Measurements

The part "Measure" has the last value of each series. Enter opens its chart.

| Key | |
|---|---|
| `t` | choose the period: from 10 minutes to 30 days, or from and to |
| `+`, `-` | zoom in, zoom out |
| `←`, `→` | earlier, later |
| `0`, `r` | back to the newest values, read again |
| `↑`, `↓` | another series |
| `y` | copy the values as CSV |

For more than 3 hours the server sends the lowest and highest value of each minute, hour or day. The line is the middle between them.

### Log files

The part "Logs" lists the log files which were requested from the device in the last 30 days.

| Key | |
|---|---|
| `g` | get a log file: which log, the period, only lines with a text, and how many lines at most |
| enter | show the file |
| `t` | get it again, for the same time until now |
| `w` | save it to a file |

### Search in logs and configurations

The view of a log file, a configuration or a file of an event has the keys of `less` and `vim`.

| Key | |
|---|---|
| `/`, `n`, `N` | search while you type, next match, previous match |
| `&` | show only the lines which match. `!text` shows those which do not |
| `+`, `-` | more or fewer lines around those of the filter |
| `ctrl+r` | while you type: use a regular expression, e.g. `error\|warn` or `timeout=\d+` |
| `ctrl+t` | while you type: match case |
| `↑`, `↓` | while you type: earlier searches |
| `:`, `g`, `G` | go to a line, to the start, to the end |
| space, `b` | one page down, up. `ctrl+d` and `ctrl+u` move half a page |
| `S` | wrap long lines or not. Without wrapping, `←` and `→` move sideways |
| `#` | numbers of the lines |
| `y`, `w` | copy the file, or only the lines of the filter. Save the whole file |

A plain search ignores the case, unless you type a capital letter. If you remove the filter, the current line stays on the screen, with the lines around it. Escape clears the search, then the filter, then closes the file.

### Remote access

The part "Access" lists the remote access configurations of the device. Passwords and keys are never shown.

| Key | |
|---|---|
| enter | connect with SSH if it is a passthrough. The others, e.g. VNC, open in the web UI |
| `U` | connect as another user |
| `n`, `D` | new passthrough, delete |

SSH uses the terminal until you leave it with `exit`. While it connects, Ctrl+C cancels and comes back to the device. If the connection fails, its message stays until you press enter, and the terminal is put back as it was.

### Child devices and external IDs

The part "Children" shows the child devices as a tree, up to 5 levels and 300 devices. Enter opens one, and escape comes back. `+` adds devices, and `-` removes one from its parent, which does not delete the device.

The part "IDs" has the external IDs by which the device is found. `y` copies one, `n` adds one, and `D` removes it. A device which connects with a removed ID is registered as a new one.

### Live lists

Alarms, events, operations and bulk operations are read again every 5 seconds. New rows have a `•` for a moment, and the cursor stays on its row. `R` pauses and continues. Nothing is updated while a dialog is open or you type a search.

### Many rows at once

- Select with `a` or `A`, then choose an action. `A` reads up to 10,000 rows, with the search and the filter which are set.
- A change runs in parts of 50 rows. The line at the bottom shows how far it is, and you can go on working or stop it with `c` and `x`.
- If something fails, the rows are read again to find out which ones. `c` shows them, and `r` tries only those again.
- Rows which have the value already are left out, e.g. alarms which are acknowledged.
- `e` with several devices opens only the JSON which is the same in all of them. What you change is sent to each one.
- To delete 10 or more rows, you must type their number.
- For more devices than you want to wait for, use `o` on a group: the server sends a bulk operation, also when the screen is closed.

### Read JSON

The JSON is a tree. Long lists and the entries of lists start folded, and a folded line shows what is inside.

| Key | |
|---|---|
| enter, `h`, `l` | fold and unfold. `h` also goes to the property around it. Where the JSON is not a section of a page, `←` and `→` do the same |
| `b` | show or hide the built-in fields: the links to parents, children and the object itself. They are hidden at first |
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

A shell command for one device is sent when you press enter. Other operations, and commands for several devices, ask first. Getting a configuration only asks if there is a warning.

The result opens when the operations are sent, and is updated for up to 10 minutes. On the page of a device it only opens for shell commands, as the operations are at the bottom. You can close it and go on: a message appears at the end, and `c` shows the output again. An operation can't be undone.

The dialog warns if a device is not available, or does not list the operation as supported.

A service offers its commands if it lists `c8y_ServiceCommand` in its `c8y_SupportedOperations`. Without `c8y_SupportedServiceCommands`, these are start, stop and restart. The operation is sent to the service itself, as in the web UI.

On a group, `o` creates a bulk operation. It asks when to start, and how long to wait between two devices.

In the panel, type to filter, `space` to add or remove, and enter to review. Escape goes back one step: the filter, the chosen changes, then the list.

Each change is shown in a dialog first. `y` makes it, escape and enter cancel, and `c` shows the c8y commands. If the commands were left on, they are also printed when the screen is closed.

The mouse works for everything on the screen: tabs, rows, the first column to select, groups, buttons, the keys at the bottom, and the wheel.

### Copy text

- Drag over a text with the mouse to select it. It is copied when you release the button, without the frame and without what is next to it. Escape stops the selection.
- `y` copies the ID of the row, or of all selected rows. In JSON it copies the value, in the result of a shell command the whole output, in a configuration the whole file, and in the changes (`c`) the list or the c8y commands which are shown.
- To use the selection of the terminal instead, hold Shift (Option in iTerm2, Fn in the macOS Terminal).

The colors follow a dark or light terminal. With less than 96 columns, the panel opens in place of the list.

## Rules

- Only `y` or the Apply button in the dialog changes something. This is also true for undo.
- Leaving waits for the command which runs, starts no further one, and prints what was not done. A second Ctrl+C leaves at once.
- Changes run one after the other. A row which is being changed can't be changed again until the result is known.
- The changes run through c8y, so the session mode and the activity log apply. The commands have `--force`, as the screen has asked already.
- If you set `defaults.confirm`, c8y always asks by itself. This is not possible inside the screen, so each change fails with a message.
- Everything is read again after a change, and compared with what was asked for. What was not changed is shown as an error, also when c8y stopped after 10 errors.
- Undo only takes back what was really changed. For JSON, it shows the differences first, like an edit. What was created, deleted or sent can't be undone.
- Keys which are pressed while the server searches for devices wait for the result, so they are never for a device of the last search.
- The own applications of a tenant are not shown, as they are not subscriptions.

## Limits

- One request for each user is needed for the groups, so only the visible rows and the next page are loaded. The search does not find groups for this reason. Use `f`.
- `f` for an application asks every tenant, as there is no single request for it.
- Changes of groups, permissions and applications are made one after the other. Others use 5 workers, unless you set your own number.
- Long lists are read 100 at a time. The search of alarms, events, operations and the audit log only looks at the newest 2000, as the server can't search their text. Their filter looks at all.
- A device group shows its own devices, not the ones of its subgroups.
- The page of a device shows the alarms and operations of the last 30 days, at most 50. The series of the measurements are the ones of the newest 500.
- Not here, though the web UI has it: dashboards, smart rules, the map, the viewers for VNC and Telnet, the upload of applications, configurations without a type (`c8y_Configuration` with a text), inventory roles and single sign-on.
- The fake server can't search in several fields at once, and accepts invalid queries. The proxy of the demo does the search and rejects invalid queries, following the API documentation.
- The fake server does not store which tenant has which application, does not count alarms, and does not run bulk operations. The proxy of the demo does it, so these parts were tested against our own idea of the API, not against the one of Cumulocity.
- Log files, remote access, child devices, external IDs, device profiles, charts, live lists, usage and files were only tried with the fake server and simulated devices, not with a tenant. An SSH connection was not tried, only one which fails.
- It was not tried on Windows, or with more than a few hundred users and devices.

## Tests

```bash
go test ./...
```

```bash
./test-e2e.sh
```

The second one runs the real screen in a pseudo-terminal against the fake server, and checks the result on the server. `SNAPSHOTS=<folder>` writes the screens with colors to files.
