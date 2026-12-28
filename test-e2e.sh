#!/usr/bin/env bash
# Runs the real screen in a pseudo-terminal against the fake server, and checks the result.
# Arguments are for the test binary, e.g. ./test-e2e.sh -test.run Groups
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/c8y-admin-e2e.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT
export GOWORK=off
(cd "$HERE" && go test -c -o "$WORK/admin.test" .)
{
    echo '#!/usr/bin/env bash'
    printf 'C8Y_ADMIN_E2E=1 exec %q -test.v -test.run E2E' "$WORK/admin.test"
    [ $# -eq 0 ] || printf ' %q' "$@"
    echo
} >"$WORK/run.sh"
chmod +x "$WORK/run.sh"
DEMO_CHECK="$WORK/run.sh" "$HERE/demo.sh"
