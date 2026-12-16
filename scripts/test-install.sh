#!/usr/bin/env bash
# Only for a fresh, disposable Ubuntu runner. Uses the real systemd manager.
set -euo pipefail
fail() { echo "Smoke test failed: $*" >&2; exit 1; }

app=/opt/go-vod
unit=go-vod.service
unit_file=/etc/systemd/system/$unit
release=$(realpath -- "${1:?pass the release directory}")
binary=$release/linux
[[ $EUID == 0 && -d /run/systemd/system ]] || fail 'requires root on Linux with systemd'
[[ -s $binary && -s $release/config.json && -f install.sh ]] || fail 'missing release or installer'
for path in "$app" "$unit_file"; do
    [[ ! -e $path && ! -L $path ]] || fail "refusing existing $path"
done
[[ $(systemctl show -p LoadState --value "$unit") == not-found ]] || fail 'unit already exists'
if getent passwd go-vod || getent group go-vod; then fail 'existing service account or group'; fi

work=$(mktemp -d)
holder=''
installed=false
cleanup() {
    if [[ -n $holder ]]; then kill "$holder" 2>/dev/null || true; wait "$holder" || true; fi
    if $installed; then
        journalctl -u "$unit" --no-pager -n 25 || true
        bash install.sh --uninstall || true
    fi
    rm -f -- "$work"/{config,invalid,port}
    rmdir -- "$work"
}
trap cleanup EXIT

port=$(python3 -I -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')
check_running() {
    local pid
    systemctl is-enabled --quiet "$unit"
    systemctl is-active --quiet "$unit"
    pid=$(systemctl show -p MainPID --value "$unit")
    [[ $pid -gt 1 && $(stat -c %U "/proc/$pid") == go-vod ]] || fail 'wrong service user'
    [[ $(stat -c %U:%G:%a "$app/config.json") == root:go-vod:640 ]] || fail 'config permissions'
    [[ $(stat -c %U:%G:%a "$app/go-vod") == root:root:755 ]] || fail 'binary permissions'
    cmp "$binary" "$app/go-vod"
    cmp "$work/config" "$app/config.json"
    for _ in {1..30}; do
        if [[ $(curl -q -fs --noproxy '*' --max-time 2 "http://127.0.0.1:$port/healthz") == ok ]]; then return 0; fi
        sleep 0.2
    done
    fail 'healthz'
}
expect_failure() {
    if bash install.sh "$@"; then fail "unexpected install success: $*"; fi
    check_running
}

bash install.sh --binary "$binary" --config "$release/config.json" --port "$port"
installed=true
cp "$app/config.json" "$work/config"
check_running
[[ $(runuser -u go-vod -- "$app/go-vod" --version) == 'go-vod '* ]] || fail 'missing version'
touch "$app/media/marker" "$app/mappings/marker"
bash install.sh --binary "$binary"
check_running
printf 'invalid\n' > "$work/invalid"
expect_failure --binary "$binary" --config "$work/invalid"
expect_failure --binary "$work/invalid"

# Force an address-in-use failure. The old port must still work after rollback.
setpriv --reuid=nobody --regid=nogroup --clear-groups python3 -I -u - > "$work/port" <<'PY' &
from http.server import HTTPServer, BaseHTTPRequestHandler
server = HTTPServer(('127.0.0.1', 0), BaseHTTPRequestHandler)
print(server.server_port)
server.serve_forever()
PY
holder=$!
for _ in {1..50}; do [[ -s $work/port ]] && break; sleep 0.1; done
read -r occupied < "$work/port"
expect_failure --binary "$binary" --port "$occupied"
kill -0 "$holder"

bash install.sh --uninstall
installed=false
[[ ! -e $app/go-vod && ! -e $unit_file ]] || fail 'uninstall left files'
[[ $(systemctl show -p LoadState --value "$unit") == not-found ]] || fail 'unit still loaded'
cmp "$work/config" "$app/config.json"
[[ -f $app/media/marker && -f $app/mappings/marker ]] || fail 'user data removed'
echo 'Go-VOD systemd installation smoke test passed'
