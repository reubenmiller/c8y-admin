# More sample data: demo.sh reads this file after it created the users and devices.
# $WORK/joined.csv has: name,critical,major,warning,group,id

# rows <number of devices> <number of rows for each>: JSON lines with id, name and n
rows() {
    awk -F, -v d="$1" -v k="$2" 'NR <= d { for (i = 0; i < k; i++) printf "{\"id\":\"%s\",\"name\":\"%s\",\"n\":%d,\"d\":%d}\n", $6, $1, i, NR }' "$WORK/joined.csv"
}
quiet() { "$@" --force --workers 10 >/dev/null; }

rows 30 40 | quiet c8y measurements create --device - --type demo_Environment --template \
    "{time: _.Now('-' + (input.value.n * 9 + 1) + 'min'), c8y_Temperature: {T: {value: 20 + input.value.d % 5 + std.round(60 * std.sin(input.value.n / 5 + input.value.d)) / 10, unit: 'C'}}, demo_Pressure: {inlet: {value: 4 + std.round(100 * std.cos(input.value.n / 9)) / 100, unit: 'bar'}, outlet: {value: 3.2 + (input.value.n * 7 % 11) / 20, unit: 'bar'}}}" &
# a week for the first three devices, one value in 30 minutes, with a day without values
rows 3 336 | awk -F'"n":' '{ n = $2 + 0; if (n >= 12 && !(n >= 100 && n < 148)) print }' | quiet c8y measurements create --device - --type demo_Environment --template \
    "{time: _.Now('-' + (input.value.n * 30) + 'min'), c8y_Temperature: {T: {value: 20 + input.value.d % 5 + std.round(50 * std.sin(input.value.n / 8) + 10 * std.sin(input.value.n * 2)) / 10, unit: 'C'}}, demo_Pressure: {inlet: {value: 4 + std.round(100 * std.cos(input.value.n / 20)) / 100, unit: 'bar'}, outlet: {value: 3.2 + (input.value.n * 7 % 11) / 20, unit: 'bar'}}}" &
rows 80 3 | quiet c8y events create --device - --template \
    "local kind = ['demo_Door', 'c8y_LocationUpdate', 'demo_Login'][input.value.n]; {type: kind, text: {demo_Door: 'The cabinet was opened', c8y_LocationUpdate: 'The position was updated', demo_Login: 'Local login of the user service'}[kind], time: _.Now('-' + (input.value.d * 7 + input.value.n * 41) + 'min')}" &
rows 90 1 | quiet c8y operations create --device - --template \
    "local ops = [{description: 'Restart device', c8y_Restart: {}}, {description: 'Shell command: df -h', c8y_Command: {text: 'df -h'}}, {description: 'Update the configuration', c8y_DownloadConfigFile: {type: 'tedge.toml', url: 'https://example.com/tedge.toml'}}]; ops[input.value.d % 3] + {deviceName: input.value.name}" &

# external IDs of the first devices
awk -F, 'NR <= 20 { print $6, NR }' "$WORK/joined.csv" | while read -r id n; do
    c8y identity create --device "$id" --type c8y_Serial --name "$(printf 'SN-%05d' "$n")" --force </dev/null >/dev/null
done &

# child devices in three levels below Gateway 204. It is left out if there are fewer devices
idOf() { awk -F, -v n="$1" '$1 == n { print $6 }' "$WORK/joined.csv"; }
while IFS=, read -r parent child; do
    p="$(idOf "$parent")" c="$(idOf "$child")"
    [ -z "$p" ] || [ -z "$c" ] || c8y devices children assign --id "$p" --childType device --child "$c" --force </dev/null >/dev/null
done <<LIST &
Gateway 204,Pump 206
Gateway 204,Valve 207
Gateway 204,Gateway 209
Gateway 209,Pump 211
Gateway 209,Valve 212
Valve 212,Chiller 215
LIST

# services of the first devices
awk -F, 'NR <= 12 { print $6 }' "$WORK/joined.csv" | while read -r id; do
    for name in tedge-agent tedge-mapper-c8y mosquitto collectd; do
        status=up; [ "$name$((id % 4))" = collectd1 ] && status=down
        # collectd can't be controlled, and mosquitto has its own command
        can='"c8y_SupportedOperations":["c8y_ServiceCommand"],'
        [ "$name" = collectd ] && can=
        [ "$name" = mosquitto ] && can="$can"'"c8y_SupportedServiceCommands":["START","STOP","RESTART","RELOAD_CONFIG"],'
        c8y inventory children create --id "$id" --childType addition \
            --data "{\"name\":\"$name\",\"type\":\"c8y_Service\",\"serviceType\":\"systemd\",$can\"status\":\"$status\"}" --force </dev/null >/dev/null
    done
done &

# remote access of the first devices
awk -F, '$1 ~ /^(Pump 001|Valve 002|Meter 003|Gateway 004|Chiller 005)$/ { print $6 }' "$WORK/joined.csv" | while read -r id; do
    c8y remoteaccess configurations create-passthrough --device "$id" --name ssh --force </dev/null >/dev/null
    c8y remoteaccess configurations create-vnc --device "$id" --name display --hostname 192.0.2.20 --port 5900 --force </dev/null >/dev/null
done &

# events with a file, a text and a small picture
(
    id="$(awk -F, '$1 == "Pump 001" { print $6 }' "$WORK/joined.csv")"
    printf 'Self test of the pump\nPressure sensor: ok\nMotor: ok\n' >"$WORK/selftest.log"
    printf 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8DwHwAFBQIAX8jx0gAAAABJRU5ErkJggg==' | base64 -d >"$WORK/photo.png"
    # attach <type> <text> <file> <age>
    attach() {
        event="$(c8y events create --device "$id" --type "$1" --text "$2" --time "$4" --force --select id -o csv </dev/null)"
        c8y events createBinary --id "$event" --file "$3" --force </dev/null >/dev/null
    }
    attach demo_SelfTest "Self test finished" "$WORK/selftest.log" -5min
    attach demo_Photo "Photo of the pump" "$WORK/photo.png" -10min
) &

# repository
(
    while IFS=, read -r name kind text versions; do
        id="$(c8y software create --name "$name" --softwareType "$kind" --description "$text" --force --select id -o csv </dev/null)"
        for version in $versions; do
            c8y software versions create --software "$id" --version "$version" --url "https://packages.example.com/$name-$version.deb" --force </dev/null >/dev/null
        done
    done <<LIST
nano,apt,Small text editor,7.2 8.0 8.1
htop,apk,Process viewer,3.3.0
mosquitto,apt,MQTT broker,2.0.18 2.0.20
tedge,apt,Agent for devices,1.4.2 1.5.0 1.5.1
node-red,container,Flow editor,3.1.9 4.0.2
LIST
) &
(
    id="$(c8y firmware create --name demo-os --description "Operating system of the demo devices" --force --select id -o csv </dev/null)"
    for version in 4.2.1 4.3.0 5.0.0; do
        c8y firmware versions create --firmware "$id" --version "$version" --url "https://packages.example.com/demo-os-$version.img" --force </dev/null >/dev/null
    done
    for name in "Line 1" "Line 2" "Test bench"; do
        c8y configuration create --name "$name" --configurationType tedge.toml --deviceType demo_Pump --url "https://example.com/config.toml" --force </dev/null >/dev/null
    done
    c8y inventory create --data '{"name":"Standard pump","type":"c8y_Profile","c8y_Filter":{"type":"demo_Pump"},"c8y_DeviceProfile":{"firmware":{"name":"demo-os","version":"4.3.0","url":"https://packages.example.com/demo-os-4.3.0.img"},"software":[{"name":"nano","version":"8.1","action":"install","url":" "}]}}' --force </dev/null >/dev/null
    c8y inventory create --data '{"name":"Gateway line","type":"c8y_Profile","c8y_Filter":{"type":"demo_Gateway"},"c8y_DeviceProfile":{"firmware":{"name":"demo-os","version":"5.0.0","url":"https://packages.example.com/demo-os-5.0.0.img"},"software":[{"name":"mosquitto","version":"2.0.20","softwareType":"apt","action":"install","url":"https://packages.example.com/mosquitto-2.0.20.deb"}],"configuration":[{"name":"Line 1","type":"tedge.toml","url":"https://example.com/config.toml"}]}}' --force </dev/null >/dev/null
    printf 'hello' >"$WORK/notes.txt"
    c8y binaries create --file "$WORK/notes.txt" --force </dev/null >/dev/null
    c8y smartgroups create --name "All pumps" --query "type eq 'demo_Pump'" --force </dev/null >/dev/null
    c8y smartgroups create --name "With critical alarms" --query "c8y_ActiveAlarmsStatus.critical gt 0" --force </dev/null >/dev/null
) &

# tenant
(
    for i in 01 02 03 04 05 06; do
        c8y deviceregistration register --id "gateway-$i" --force </dev/null >/dev/null
    done
    i=0
    while IFS=, read -r category key value; do
        c8y tenantoptions create --category "$category" --key "$key" --value "$value" --force </dev/null >/dev/null
    done <<LIST
alarm.type.mapping,demo_Heat,MAJOR|Too hot
configuration,support.url,https://support.example.com
demo.settings,interval,30
demo.settings,mode,normal
demo.settings,region,north
LIST
    c8y retentionrules create --dataType MEASUREMENT --maximumAge 30 --force </dev/null >/dev/null
    c8y retentionrules create --dataType EVENT --type demo_Door --maximumAge 14 --force </dev/null >/dev/null
    for i in 1 2 3 4 5 6 7 8; do
        c8y auditrecords create --type User --activity "User updated" --text "The groups of the user were changed" --source admin --time "-${i}h" --force --data "user=admin,severity=INFORMATION" </dev/null >/dev/null
        c8y auditrecords create --type Operation --activity "Operation updated" --text "The status is now SUCCESSFUL" --source 1 --time "-$((i * 25))min" --force --data "user=device_pump-001,severity=INFORMATION" </dev/null >/dev/null
    done
    c8y userroles list --pageSize 6 --select id -o csv </dev/null | c8y userroles addRoleToGroup --group operators --role - --force >/dev/null
    c8y userroles list --pageSize 2 --select id -o csv </dev/null | c8y userroles addRoleToGroup --group readers --role - --force >/dev/null
) &
wait
