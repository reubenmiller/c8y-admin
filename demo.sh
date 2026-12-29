#!/usr/bin/env bash
# Try the admin screen with sample data. No tenant is needed, and your own sessions, settings
# and extensions are not read or changed.
#
#   ./demo.sh [--mode dev|qual|prod] [--users 200] [--devices 250] [--delay 100ms] [--list alarms]
#
#   --mode   session mode: dev allows everything, qual no removing, prod is read-only
#   --users  number of users to create
#   --devices number of devices to create. They are simulated: no command runs on your computer
#   --list   the first list, e.g. alarms
#   --delay  extra time for each request, to feel like a tenant. 0 turns it off
#
# It builds c8y and the fake server (their versions are in demo/tools/go.mod), and installs the extension in a
# temporary home folder. Everything is stopped and deleted at the end.
set -euo pipefail

MODE=dev
USERS=200
DEVICES=250
DELAY=100ms
LIST=
while [ $# -gt 0 ]; do
    case "$1" in
        --mode) MODE="${2:?}"; shift 2 ;;
        --users) USERS="${2:?}"; shift 2 ;;
        --devices) DEVICES="${2:?}"; shift 2 ;;
        --delay) DELAY="${2:?}"; shift 2 ;;
        --list) LIST="${2:?}"; shift 2 ;;
        -h|--help) sed -n '2,/^set /p' "$0" | sed '$d; s/^# \{0,1\}//'; exit 0 ;;
        *) echo "unknown option: $1 (see --help)" >&2; exit 2 ;;
    esac
done

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# Forget the active session and all c8y settings of the caller. With CI=true c8y ignores the mode of the session
unset $(env | sed -n 's/^\(C8Y_[A-Za-z0-9_]*\)=.*/\1/p') BW_SESSION CI
export GOWORK=off

WORK="$(mktemp -d "${TMPDIR:-/tmp}/c8y-admin-demo.XXXXXX")"
PIDS=()
cleanup() {
    for pid in ${PIDS[@]+"${PIDS[@]}"}; do kill "$pid" 2>/dev/null || true; done
    wait 2>/dev/null || true
    rm -rf "$WORK"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

echo "Building (the first time takes a minute or two)"
mkdir -p "$WORK/bin" "$WORK/ext/bin" "$WORK/home"
BUILDS=()
(cd "$HERE/demo/tools" && go build -o "$WORK/bin/" github.com/reubenmiller/go-c8y-cli/v2/cmd/c8y github.com/reubenmiller/go-c8y/v2/cmd/c8y-fakeserver) & BUILDS+=($!)
(cd "$HERE" && go build -o "$WORK/ext/bin/c8y-admin" . && go build -o "$WORK/bin/" ./demo/proxy) & BUILDS+=($!)
for pid in "${BUILDS[@]}"; do wait "$pid"; done
cp "$HERE/extension.yaml" "$WORK/ext/"

# wait_for <name> <log file>: prints the value of the line <name>=<value>
wait_for() {
    local value
    for _ in $(seq 1 100); do
        value="$(sed -n "s/^$1=//p" "$2" | head -n1)"
        [ -n "$value" ] && { echo "$value"; return; }
        sleep 0.1
    done
    echo "the server did not start:" >&2
    cat "$2" >&2
    return 1
}

"$WORK/bin/c8y-fakeserver" --addr 127.0.0.1:0 >"$WORK/server.log" 2>&1 </dev/null & PIDS+=($!)
DIRECT="$(wait_for C8Y_HOST "$WORK/server.log")"
# new values and alarms come in while the demo is used. The tests need it to stand still
LIVE=1
[ -z "${DEMO_CHECK:-}" ] || LIVE=
DEMO_LIVE="$LIVE" AGENT_USER=t12345/admin AGENT_PASSWORD=admin-pass "$WORK/bin/proxy" "$DIRECT" "$DELAY" >"$WORK/proxy.log" 2>&1 </dev/null & PIDS+=($!)
SLOW="$(wait_for PROXY "$WORK/proxy.log")"

export HOME="$WORK/home" C8Y_SESSION_HOME="$WORK/home/sessions" PATH="$WORK/bin:$PATH"
export C8Y_SETTINGS_EXTENSIONS_DATADIR="$WORK/home/extensions"
export C8Y_SETTINGS_EXTENSIONS_SYSTEMDIRS="$WORK/home/extensions-system"
export C8Y_TENANT=t12345 C8Y_USER=admin C8Y_USERNAME=admin C8Y_PASSWORD=admin-pass
mkdir -p "$C8Y_SESSION_HOME" "$C8Y_SETTINGS_EXTENSIONS_DATADIR" "$C8Y_SETTINGS_EXTENSIONS_SYSTEMDIRS"

echo "Creating $USERS users, $DEVICES devices and 24 tenants"
awk -v n="$USERS" 'BEGIN {
    split("Alex Bo Casey Dana Eli Finn Gray Harper Indy Jules Kai Lee Max Noa Ona Pat Quinn Robin Sam Toni", first, " ")
    split("Archer Baker Carter Dyer Ellis Fisher Gardner Hunter Ives Jensen Kim Lopez Mason Novak Olsen Porter Reyes Silva Tanaka Weaver", last, " ")
    print "userName,email,firstName,lastName,enabled"
    print "admin,admin@example.com,Demo,Admin,true"
    for (i = 0; i < n; i++) {
        f = first[i % 20 + 1]; l = last[(i * 7 + int(i / 20)) % 20 + 1]
        name = tolower(f "." l) (i >= 400 ? i : "")
        print name "," name "@example.com," f "," l "," (i % 17 == 5 ? "false" : "true")
    }
    for (i = 1; i <= 12; i++) printf "device_pump-%03d,,,,true\n", i
}' >"$WORK/users.csv"
awk 'BEGIN {
    split("Acme Beta Core Delta Elm Fjord Glen Harbor Iris Juno Kite Lumen", first, " ")
    print "id,domain,company,status,adminName,adminEmail"
    for (i = 0; i < 24; i++) {
        c = first[i % 12 + 1]
        print "t" 20001 + i "," tolower(c) i ".example.com," c (i < 12 ? " Works" : " Energy") "," (i % 9 == 4 ? "SUSPENDED" : "ACTIVE") ",admin,admin@example.com"
    }
}' >"$WORK/tenants.csv"
awk -v n="$DEVICES" 'BEGIN {
    split("Pump Valve Meter Gateway Chiller", kind, " "); split("Berlin Oslo Porto Turin Lyon", site, " ")
    print "name,type,serial,model,online,critical,major,warning,group"
    for (i = 0; i < n; i++) {
        k = kind[i % 5 + 1]
        printf "%s %03d,demo_%s,SN-%05d,%s-X%d,%s,%d,%d,%d,%s\n", k, i + 1, k, 48000 + i * 7, toupper(substr(k, 1, 2)), i % 3 + 1,
            (i % 8 == 6 ? "false" : "true"), (i % 11 == 3), (i % 7 == 2 ? 2 : 0), (i % 5 == 1), site[int(i / 2) % 5 + 1]
    }
}' >"$WORK/devices.csv"
cat >"$WORK/device.jsonnet" <<'JSONNET'
local row = input.value;
local packages = ['alsa-utils', 'bash', 'busybox', 'curl', 'dbus', 'dnsmasq', 'dropbear', 'e2fsprogs', 'ethtool', 'gawk', 'gzip', 'htop',
    'iproute2', 'iptables', 'jq', 'kmod', 'less', 'libcurl', 'libssl', 'logrotate', 'mosquitto', 'nano', 'netbase', 'nftables', 'openssl',
    'opkg', 'pciutils', 'procps', 'python3', 'rsync', 'sed', 'sqlite', 'strace', 'sudo', 'systemd', 'tar', 'tcpdump', 'tedge', 'tedge-agent',
    'tedge-mapper', 'tzdata', 'udev', 'usbutils', 'util-linux', 'vim', 'wget', 'xz', 'zlib'];
{
    name: row.name, type: row.type, c8y_IsDevice: {}, com_cumulocity_model_Agent: {},
    c8y_Hardware: { serialNumber: row.serial, model: row.model, revision: '1.2' },
    c8y_Firmware: { name: 'demo-os', version: '4.2.1' },
    c8y_SoftwareList: [
        { name: packages[i], version: '%d.%d.%d' % [1 + i % 5, i % 9, i % 4], softwareType: if i % 12 == 7 then 'container' else 'apt', url: 'https://packages.example.com/' + packages[i] + '.ipk' }
        for i in std.range(0, std.length(packages) - 1)
    ],
    c8y_Network: {
        c8y_LAN: { name: 'eth0', ip: '192.0.2.10', netmask: '255.255.255.0', mac: '02:00:00:00:00:01', enabled: 1 },
        c8y_DHCP: { enabled: 0, dns1: '192.0.2.1', addrRange: { start: '192.0.2.100', end: '192.0.2.200' } },
    },
    c8y_Notes: 'Installed next to the cooling unit. The power supply was replaced in spring, and the sensor was calibrated afterwards. Call the control room before a restart.',
    c8y_Agent: { name: 'demo-agent', version: '1.0.0' },
    c8y_SupportedOperations: ['c8y_Restart', 'c8y_SoftwareUpdate', 'c8y_Firmware', 'c8y_DownloadConfigFile', 'c8y_UploadConfigFile', 'c8y_DeviceProfile', 'c8y_LogfileRequest'] + (if row.type == 'demo_Meter' then [] else ['c8y_Command']),
    c8y_SupportedConfigurations: ['tedge.toml', 'mosquitto.conf'],
    c8y_SupportedLogs: ['software-management', 'tedge-agent', 'mosquitto'],
    c8y_RequiredAvailability: { responseInterval: 60 },
    c8y_Availability: { status: if std.toString(row.online) == 'true' then 'AVAILABLE' else 'UNAVAILABLE', lastMessage: _.Now('-3min') },
    c8y_ActiveAlarmsStatus: { critical: row.critical, major: row.major, warning: row.warning },
    demo_Settings: { interval: 30, unit: 'bar', limits: { low: 1.5, high: 8.25 }, tags: ['line 1', 'indoor'] },
}
JSONNET
# In the background, as bash ignores errors in a block with "||"
(
    trap - EXIT INT TERM
    export C8Y_HOST="$DIRECT" C8Y_MODE=dev
    printf 'business\noperators\nreaders\nShift leads\nmaintenance\n' |
        c8y usergroups create --force
    c8y util repeatcsv "$WORK/users.csv" |
        c8y users create --template "input.value + {enabled: input.value.enabled == true || input.value.enabled == 'true'}" --force --workers 10
    # members <group> <every nth user> <start>
    members() {
        awk -F, -v n="$2" -v s="$3" 'NR > 2 && $1 !~ /^device_/ && (NR - 3) % n == s { print $1 }' "$WORK/users.csv" |
            c8y userreferences addUserToGroup --group "$1" --force --workers 5
    }
    members readers 2 0
    members operators 3 1
    members business 5 2
    members "Shift leads" 11 3
    echo admin | c8y userreferences addUserToGroup --group admins --force
    c8y util repeatcsv "$WORK/tenants.csv" | c8y tenants create --template "input.value" --force --workers 10
    c8y extensions install "$WORK/ext"
    c8y util repeatcsv "$WORK/devices.csv" | c8y devices create --template "$WORK/device.jsonnet" --force --workers 10 >/dev/null
    # name,id of each device
    c8y devices list --includeAll --select name,id -o csv | sort >"$WORK/ids.csv"
    awk -F, 'NR > 1 { print $1 "," $6 "," $7 "," $8 "," $9 }' "$WORK/devices.csv" | sort | join -t, - "$WORK/ids.csv" >"$WORK/joined.csv"
    for site in Berlin Oslo Porto Turin Lyon; do
        group="$(c8y devicegroups create --name "$site" --force --select id -o csv </dev/null)"
        awk -F, -v s="$site" '$5 == s { print $6 }' "$WORK/joined.csv" |
            c8y devicegroups children assign --id "$group" --childType asset --force --workers 10 >/dev/null
    done
    # alarms <column> <severity> <text>
    alarms() {
        awk -F, -v c="$1" '{ for (i = 0; i < $c; i++) print $6 "," i }' "$WORK/joined.csv" | while IFS=, read -r id n; do
            printf '{"id":"%s","n":%d}\n' "$id" "$n"
        done | c8y alarms create --device - --severity "$2" --text "$3" --template "{type: 'demo_$2_' + input.value.n}" --force --workers 10 >/dev/null
    }
    alarms 2 CRITICAL "Pressure is above the limit"
    alarms 3 MAJOR "Temperature sensor does not answer"
    alarms 4 WARNING "Filter should be replaced soon"
    # shellcheck source=demo/data.sh
    . "$HERE/demo/data.sh"

    # The proxy stores the applications of the tenants
    export C8Y_HOST="$SLOW"
    # subscribe <application> <every nth tenant> <start>
    subscribe() {
        awk -F, -v n="$2" -v s="$3" 'NR > 1 && (NR - 2) % n == s { print $1 }' "$WORK/tenants.csv" |
            c8y tenants applications enable --tenant - --application "$1" --force --workers 24
    }
    subscribe cockpit 1 0
    subscribe devicemanagement 2 0
    subscribe smartrule 3 1
    subscribe oee 7 2
) >"$WORK/setup.log" 2>&1 </dev/null &
wait $! || { grep ERROR "$WORK/setup.log" >&2 || tail "$WORK/setup.log" >&2; exit 1; }

export C8Y_HOST="$SLOW" C8Y_MODE="$MODE"
if [ -n "${DEMO_CHECK:-}" ]; then
    # used by the test: run a script with this session instead of the screen
    "$DEMO_CHECK"
else
    c8y admin $LIST
fi
