#!/usr/bin/env bash
# Try the admin screen with sample data. No tenant is needed, and your own sessions, settings
# and extensions are not read or changed.
#
#   extensions/c8y-admin/demo.sh [--mode dev|qual|prod] [--users 200] [--delay 100ms]
#
#   --mode   session mode: dev allows everything, qual no removing, prod is read-only
#   --users  number of users to create
#   --delay  extra time for each request, to feel like a tenant. 0 turns it off
#
# It builds c8y and the fake server of this checkout, and installs the extension in a
# temporary home folder. Everything is stopped and deleted at the end.
set -euo pipefail

MODE=dev
USERS=200
DELAY=100ms
while [ $# -gt 0 ]; do
    case "$1" in
        --mode) MODE="${2:?}"; shift 2 ;;
        --users) USERS="${2:?}"; shift 2 ;;
        --delay) DELAY="${2:?}"; shift 2 ;;
        -h|--help) sed -n '2,/^set /p' "$0" | sed '$d; s/^# \{0,1\}//'; exit 0 ;;
        *) echo "unknown option: $1 (see --help)" >&2; exit 2 ;;
    esac
done

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"

# Forget the active session and all c8y settings of the caller
unset $(env | sed -n 's/^\(C8Y_[A-Za-z0-9_]*\)=.*/\1/p') BW_SESSION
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
(cd "$ROOT" && go build -o "$WORK/bin/" ./cmd/c8y github.com/reubenmiller/go-c8y/v2/cmd/c8y-fakeserver) & BUILDS+=($!)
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
"$WORK/bin/proxy" "$DIRECT" "$DELAY" >"$WORK/proxy.log" 2>&1 </dev/null & PIDS+=($!)
SLOW="$(wait_for PROXY "$WORK/proxy.log")"

export HOME="$WORK/home" C8Y_SESSION_HOME="$WORK/home/sessions" PATH="$WORK/bin:$PATH"
export C8Y_SETTINGS_EXTENSIONS_DATADIR="$WORK/home/extensions"
export C8Y_SETTINGS_EXTENSIONS_SYSTEMDIRS="$WORK/home/extensions-system"
export C8Y_TENANT=t12345 C8Y_USER=admin C8Y_USERNAME=admin C8Y_PASSWORD=admin-pass
mkdir -p "$C8Y_SESSION_HOME" "$C8Y_SETTINGS_EXTENSIONS_DATADIR" "$C8Y_SETTINGS_EXTENSIONS_SYSTEMDIRS"

echo "Creating $USERS users and 24 tenants"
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
    c8y admin
fi
