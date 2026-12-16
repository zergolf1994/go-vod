#!/usr/bin/env bash
# Install the prebuilt GitHub Release as a single systemd service.
set -euo pipefail
export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
umask 027

APP=go-vod
APP_DIR="/opt/$APP"
UNIT="$APP.service"
UNIT_PATH="/etc/systemd/system/$UNIT"
repo=zergolf1994/go-vod
prefix=$APP_DIR
binary=''
config=''
scheme=''
asset=''
machine=''
port=''
host=''
access=''
mode=''
version=''
uninstall=false
work=''
rollback=false
was_active=false
was_enabled=false

fail() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

usage() {
    cat <<'HELP'
go-vod installer for Linux with systemd
  sudo bash install.sh [--public|--private] [--port 8889] [--version v0.0.1]
  sudo bash install.sh --binary ./go-vod [--config ./config.json] [--prefix /opt/go-vod]
  sudo bash install.sh --uninstall

By default, download the latest GitHub Release. Re-run to update.
  --public       Listen on all IPv4 interfaces, disable open URL input and status
  --private      Listen on 127.0.0.1 only (default on fresh installations)
  --port PORT    HTTP or HTTPS port (default 8889)
  --mode MODE    Root source mode: local, mapped or remote
  --version TAG  Use the specified release tag instead of latest
  --repo OWNER/NAME  GitHub repository (default zergolf1994/go-vod)
  --binary FILE  Install a trusted local Linux binary without downloading
  --config FILE  Explicitly replace config.json, otherwise keep existing settings
  --prefix DIR   Absolute installation directory (default /opt/go-vod)
  --uninstall    Remove service and binary, keep config.json, .env, media and mappings
  -h, --help     Show this help
HELP
}

check_port() {
    if [[ ! $1 =~ ^[1-9][0-9]{0,4}$ ]] || (( $1 > 65535 )); then
        fail 'Port must be an integer from 1 to 65535.'
    fi
}

check_mode() {
    [[ $1 == local || $1 == mapped || $1 == remote ]] || fail 'Mode must be local, mapped or remote.'
}

parse_args() {
    while (( $# )); do
        case "$1" in
            -h|--help) usage; exit 0 ;;
            --uninstall) uninstall=true; shift ;;
            --public|--private)
                [[ -z $access ]] || fail 'Choose --public or --private, not both.'
                access=$1
                shift ;;
            --port|--mode|--version|--binary|--config|--prefix|--repo)
                [[ $# -ge 2 && -n $2 && $2 != --* ]] || fail "Missing value for $1"
                case "$1" in
                    --port) check_port "$2"; port=$2 ;;
                    --mode) check_mode "$2"; mode=$2 ;;
                    --binary) binary=$2 ;;
                    --config) config=$2 ;;
                    --prefix) prefix=${2%/} ;;
                    --repo)
                        [[ $2 =~ ^[a-zA-Z0-9_-]+/[a-zA-Z0-9_-][a-zA-Z0-9._-]*$ ]] || fail 'Expected --repo OWNER/NAME.'
                        repo=$2 ;;
                    --version)
                        [[ $2 =~ ^v[0-9][a-zA-Z0-9._+-]*$ ]] || fail 'Expected a release tag such as v0.0.1.'
                        version=$2 ;;
                esac
                shift 2 ;;
            *) fail "Unknown option $1. See --help." ;;
        esac
    done
    if $uninstall && [[ -n $version$port$mode$access$binary$config ]]; then
        fail '--uninstall cannot be combined with install options.'
    fi
    [[ -z $binary || -z $version ]] || fail '--binary and --version cannot be combined.'
    [[ $prefix =~ ^(/[a-zA-Z0-9_-][a-zA-Z0-9._-]*){2,}$ ]] || fail 'Use a dedicated absolute prefix such as /opt/go-vod.'
    APP_DIR=$prefix
    BIN="$APP_DIR/$APP"
    CONFIG="$APP_DIR/config.json"
    ENV_FILE="$APP_DIR/.env"
    FIREWALL_FILE="$APP_DIR/.vod-firewall"
}

# Only withdraw a rule that this installation added. Never enable, flush or
# reload the host firewall, and leave pre-existing allowances alone.
close_firewall() {
    [[ -f $FIREWALL_FILE ]] || return 0
    local kind old_port zone status
    read -r kind old_port zone < "$FIREWALL_FILE"
    check_port "$old_port"
    case "$kind" in
        ufw)
            status=$(LC_ALL=C ufw status)
            if grep -Eq "^$old_port/tcp[[:space:]]+ALLOW[[:space:]]+Anywhere[[:space:]]+# ${APP}[[:space:]]*$" <<< "$status"; then
                ufw --force delete allow proto tcp from 0.0.0.0/0 to any port "$old_port"
            fi ;;
        firewalld)
            if firewall-cmd --permanent --zone="$zone" --query-port="$old_port/tcp" >/dev/null; then
                firewall-cmd --permanent --zone="$zone" --remove-port="$old_port/tcp"
            fi
            if firewall-cmd --zone="$zone" --query-port="$old_port/tcp" >/dev/null; then
                firewall-cmd --zone="$zone" --remove-port="$old_port/tcp"
            fi ;;
        *) fail "Check $FIREWALL_FILE before modifying firewall rules." ;;
    esac
    rm -f -- "$FIREWALL_FILE"
}

open_firewall() {
    local kind old_port zone status
    if [[ -f $FIREWALL_FILE ]]; then
        read -r kind old_port zone < "$FIREWALL_FILE"
        if [[ $old_port == "$port" ]]; then return; fi
        close_firewall
    fi
    if command -v ufw >/dev/null && status=$(LC_ALL=C ufw status) && [[ $status == 'Status: active'* ]]; then
        if grep -Eq "^$port/tcp[[:space:]]+ALLOW[[:space:]]+Anywhere" <<< "$status"; then return; fi
        ufw allow proto tcp from 0.0.0.0/0 to any port "$port" comment "$APP"
        echo "ufw $port" > "$FIREWALL_FILE"
    elif command -v firewall-cmd >/dev/null && firewall-cmd --state >/dev/null 2>&1; then
        zone=$(firewall-cmd --get-default-zone)
        if firewall-cmd --zone="$zone" --query-port="$port/tcp" >/dev/null; then return; fi
        if firewall-cmd --permanent --zone="$zone" --query-port="$port/tcp" >/dev/null; then
            firewall-cmd --zone="$zone" --add-port="$port/tcp"
            return
        fi
        firewall-cmd --zone="$zone" --add-port="$port/tcp"
        echo "firewalld $port $zone" > "$FIREWALL_FILE"
        firewall-cmd --permanent --zone="$zone" --add-port="$port/tcp"
    else
        echo "No active UFW or firewalld detected. Check any other firewall for TCP $port."
    fi
}

uninstall_service() {
    if [[ -f $UNIT_PATH ]]; then
        systemctl disable --now "$UNIT"
        rm -f -- "$UNIT_PATH"
        systemctl daemon-reload
    fi
    rm -f -- "$BIN"
    echo "Removed $UNIT and the binary. Kept $CONFIG, $ENV_FILE, media, mappings and the service account."
}

# Leave existing JSON byte-for-byte intact on a normal update.
# Never evaluate .env as shell code. LISTEN and PORT would override the JSON.
prepare_config() {
    local source=$config result
    if [[ -z $source ]]; then
        if [[ -f $CONFIG ]]; then
            source=$CONFIG
        elif [[ -f $work/config ]]; then
            source=$work/config
        else
            fail 'First local installation requires --config FILE.'
        fi
    fi
    [[ -f $source ]] || fail "Missing configuration: $source"
    result=$(python3 -I - "$source" "$work/candidate/config.json" "$ENV_FILE" "$access" "$port" "$mode" <<'PY'
import json, pathlib, re, sys
src, dest, env = map(pathlib.Path, sys.argv[1:4])
access, port, mode = sys.argv[4:]

def unique(items):
    obj = dict(items)
    if len(items) != len(obj):
        sys.exit("Duplicate JSON setting, check config.json.")
    return obj

if src.stat().st_size > 1048576:
    sys.exit("Configuration exceeds 1 MiB.")
raw = src.read_bytes()
try:
    cfg = json.loads(raw.decode("utf-8-sig"), object_pairs_hook=unique)
except (ValueError, RecursionError) as err:
    sys.exit("Invalid config.json: " + str(err))
if not isinstance(cfg, dict) or not isinstance(cfg.get("locations", []), list):
    sys.exit("Expected a JSON object and optional locations array.")
locations = cfg.get("locations", [])
if not all(isinstance(item, dict) for item in locations):
    sys.exit("Expected objects in locations.")
address = cfg.get("listen", "127.0.0.1:8889")
if not isinstance(address, str):
    sys.exit("Invalid listen setting.")
host, sep, old_port = address.rpartition(":")
if not sep or not old_port.isdecimal():
    sys.exit("Expected listen host:port.")
if env.exists():
    for line in env.read_text(encoding="utf-8").splitlines():
        if re.match(r"^(?:export +)?(?:LISTEN|PORT)\s*=", line.strip()):
            sys.exit("Move LISTEN/PORT from .env to config.json before running the installer.")
if access:
    host = "0.0.0.0" if access == "--public" else "127.0.0.1"
if access or port:
    cfg["listen"] = host + ":" + (port or old_port)
if mode:
    key = "mode" if "mode" in cfg else "vod_mode"
    cfg[key] = mode
    if mode != "remote":
        cfg.pop("allow_direct_url", None)
    if mode == "mapped" and not (cfg.get("mapping_url") or cfg.get("mapping", {}).get("url")):
        cfg["mapping_url"] = "./mappings"
    if mode == "remote" and not (cfg.get("remote_url") or cfg.get("vod_upstream_location")):
        cfg["allow_direct_url"] = True
if host in ("0.0.0.0", "", "[::]") and access != "--public" and (
        cfg.get("allow_direct_url") or any(loc.get("allow_direct_url") for loc in locations)):
    sys.exit("Refusing an open direct URL proxy. Use --public or restrict the configuration.")
if access == "--public":
    # An anonymous public proxy would allow callers to select arbitrary origins.
    if cfg.get("allow_direct_url"):
        sys.exit("Set a fixed remote_url and remove root allow_direct_url before --public.")
    for item in list(locations):
        if item.get("allow_direct_url"):
            if item != {"location": "/remote/", "vod_mode": "remote", "allow_direct_url": True}:
                sys.exit("Restrict custom allow_direct_url locations before --public.")
            locations.remove(item)
            print("Disabled the sample /remote/ proxy for public access.", file=sys.stderr)
    cfg["vod_status"] = ""
if host and not re.fullmatch(r"[A-Za-z0-9_.-]+|\[[0-9A-Fa-f:.]+\]", host):
    sys.exit("Unsupported health check host.")
if access or port or mode:
    raw = (json.dumps(cfg, ensure_ascii=False, indent=2, allow_nan=False) + "\n").encode()
dest.write_bytes(raw)
print(host or "0.0.0.0", port or old_port, "https" if cfg.get("tls_cert_file") else "http")
PY
    ) || fail 'Cannot prepare config.json.'
    read -r host port scheme <<< "$result"
    check_port "$port"
    if [[ $host == 0.0.0.0 || $host == '[::]' ]]; then
        echo 'WARNING: Network clients can access your VOD routes. Protect private media and mappings.' >&2
    fi
}

select_arch() {
    case "$1" in
        x86_64|amd64) asset=linux; machine=3e00 ;;
        aarch64|arm64) asset=linux-arm64; machine=b700 ;;
        *) fail "Unsupported architecture: $1" ;;
    esac
}

fetch() {
    echo "Downloading $1"
    curl -q -fsSL --proto '=https' --proto-redir '=https' --connect-timeout 15 \
        --max-time 600 --retry 3 -o "$2" "$1" ||
        fail "Download failed. Check the GitHub Release and asset ${1##*/}."
}

check_sum() {
    local digest name expected='' actual
    while read -r digest name; do
        if [[ $name == "$1" ]]; then
            [[ -z $expected ]] || fail "Duplicate checksum for $1."
            expected=$digest
        fi
    done < "$work/sums"
    [[ $expected =~ ^[0-9a-f]{64}$ ]] || fail "Missing checksum for $1."
    actual=$(sha256sum < "$2")
    [[ ${actual%% *} == "$expected" ]] || fail "SHA-256 mismatch for $1."
}

check_binary() {
    local header
    header=$(od -An -v -tx1 -N20 "$1" | tr -d '[:space:]')
    [[ $header == 7f454c46020101* && ${header:36:4} == "$machine" ]] ||
        fail "The file is not a matching Linux binary ($asset)."
}

download() {
    local releases="https://github.com/$repo/releases" url
    if [[ -n $version ]]; then
        url="$releases/download/$version"
    else
        url="$releases/latest/download"
    fi
    fetch "$url/SHA256SUMS" "$work/sums"
    fetch "$url/$asset" "$work/binary"
    check_sum "$asset" "$work/binary"
    if [[ -z $config && ! -f $CONFIG ]]; then
        fetch "$url/config.json" "$work/config"
        check_sum config.json "$work/config"
    fi
}

prepare_service() {
    if ! id -u "$APP" >/dev/null 2>&1; then
        useradd --system --user-group --no-create-home --home-dir "$APP_DIR" \
            --shell /usr/sbin/nologin "$APP"
    fi
    [[ $(id -u "$APP") != 0 && $(id -gn "$APP") == "$APP" ]] ||
        fail "Expected a dedicated non-root user and group named $APP."
    local path
    for path in "$APP_DIR/media" "$APP_DIR/mappings"; do
        [[ -d $path ]] || install -d -m 0750 -o root -g "$APP" "$path"
    done
    install -d -m 0750 -o root -g "$APP" "$work/candidate"
    cat > "$work/unit" <<UNITFILE
[Unit]
Description=Go VOD packager
Wants=network-online.target
After=network-online.target

[Service]
Type=simple
User=$APP
Group=$APP
WorkingDirectory=$APP_DIR
ExecStart=$BIN --config $CONFIG
Restart=on-failure
RestartSec=5
TimeoutStopSec=40
UMask=0027
NoNewPrivileges=true
PrivateTmp=true
ProtectHome=read-only
ProtectSystem=full

[Install]
WantedBy=multi-user.target
UNITFILE
}

preflight() {
    # Execute the candidate only as the service account. --check loads .env,
    # opens configured logs and may invoke FFmpeg when transforms are enabled.
    install -m 0755 "$work/binary" "$work/candidate/$APP"
    chown root:"$APP" "$work/candidate/config.json"
    chmod 0640 "$work/candidate/config.json"
    chgrp "$APP" "$work"
    chmod 0710 "$work"
    (
        cd "$APP_DIR"
        runuser -u "$APP" -- env -i PATH="$PATH" HOME="$APP_DIR" \
            "$work/candidate/$APP" --config "$work/candidate/config.json" --check
    )
    chmod 0700 "$work"
}

healthy() {
    local i response target=$host pid
    local -a tls=()
    case "$target" in
        0.0.0.0) target=127.0.0.1 ;;
        '[::]') target='[::1]' ;;
    esac
    # The certificate can be issued for a public name instead of loopback.
    if [[ $scheme == https ]]; then tls+=(--insecure); fi
    for ((i=0; i<25; i++)); do
        if systemctl is-active --quiet "$UNIT" &&
            pid=$(systemctl show -p MainPID --value "$UNIT") && [[ $pid =~ ^[1-9][0-9]*$ ]] &&
            response=$(curl -q -fs --noproxy '*' --max-time 2 "${tls[@]}" "$scheme://$target:$port/healthz") &&
            [[ $response == ok ]] && systemctl is-active --quiet "$UNIT" &&
            [[ $(systemctl show -p MainPID --value "$UNIT") == "$pid" ]]; then
            return 0
        fi
        sleep 1
    done
    return 1
}

restore() {
    if [[ -f $1 ]]; then cp -p -- "$1" "$2"; else rm -f -- "$2"; fi
}

cleanup() {
    local result=$?
    trap - EXIT
    set +e
    local restore_failed=false
    if $rollback; then
        echo "Activation failed. Restoring previous files. Check journalctl -u $UNIT -n 50" >&2
        systemctl stop "$UNIT" 2>/dev/null
        if ! $was_enabled; then systemctl disable "$UNIT" 2>/dev/null; fi
        restore "$work/old-bin" "$BIN" || restore_failed=true
        restore "$work/old-config" "$CONFIG" || restore_failed=true
        restore "$work/old-unit" "$UNIT_PATH" || restore_failed=true
        if $restore_failed; then
            echo "Could not restore all files. Backups retained in $work" >&2
            exit 1
        fi
        systemctl daemon-reload
        if $was_active; then
            systemctl reset-failed "$UNIT" 2>/dev/null
            systemctl start "$UNIT" || { echo "Check the service. Backups retained in $work" >&2; exit 1; }
        fi
    fi
    if [[ $work == "$APP_DIR"/.install.* && -d $work ]]; then
        rm -f -- "$work"/{binary,sums,config,unit,old-bin,old-config,old-unit}
        if [[ -d $work/candidate ]]; then
            rm -f -- "$work/candidate/$APP" "$work/candidate/config.json"
            rmdir -- "$work/candidate"
        fi
        rmdir -- "$work"
    fi
    exit "$result"
}

activate() {
    if [[ -f $BIN ]]; then cp -p -- "$BIN" "$work/old-bin"; fi
    if [[ -f $CONFIG ]]; then cp -p -- "$CONFIG" "$work/old-config"; fi
    if [[ -f $UNIT_PATH ]]; then
        cp -p -- "$UNIT_PATH" "$work/old-unit"
        if systemctl is-active --quiet "$UNIT"; then was_active=true; fi
        if systemctl is-enabled --quiet "$UNIT"; then was_enabled=true; fi
    fi
    rollback=true
    if [[ -f $UNIT_PATH ]]; then systemctl stop "$UNIT"; fi
    install -m 0755 -o root -g root "$work/binary" "$BIN"
    install -m 0640 -o root -g "$APP" "$work/candidate/config.json" "$CONFIG"
    install -m 0644 -o root -g root "$work/unit" "$UNIT_PATH"
    systemctl daemon-reload
    systemctl reset-failed "$UNIT" 2>/dev/null || true
    systemctl start "$UNIT"
    sleep 1
    healthy || fail "Go-VOD did not pass the health check on port $port."
    systemctl enable "$UNIT"
    rollback=false
}

main() {
    parse_args "$@"
    [[ $(uname -s) == Linux ]] || fail 'Linux is required.'
    [[ $EUID -eq 0 ]] || fail 'Run with sudo.'
    [[ -d /run/systemd/system ]] || fail 'A running systemd instance is required.'
    local cmd path
    for cmd in systemctl flock; do
        command -v "$cmd" >/dev/null || fail "Missing command: $cmd"
    done
    exec 9>"/run/$APP.install.lock"
    flock -n 9 || fail 'Another installation is running.'
    [[ $(realpath -m -- "$APP_DIR") == "$APP_DIR" ]] || fail 'Refusing a symlink in the installation prefix.'
    if [[ -e $APP_DIR ]]; then
        [[ -d $APP_DIR && $(stat -c %u "$APP_DIR") == 0 && $(stat -c %a "$APP_DIR") =~ ^[0-7]?[0-7][0145][0145]$ ]] ||
            fail "Use a root-owned prefix without group or world write permission."
    fi
    for path in "$APP_DIR" "$APP_DIR/media" "$APP_DIR/mappings" "$BIN" "$ENV_FILE" "$CONFIG" "$UNIT_PATH" "$FIREWALL_FILE"; do
        [[ ! -L $path ]] || fail "Refusing symlink: $path"
    done
    for path in "$BIN" "$ENV_FILE" "$CONFIG" "$UNIT_PATH" "$FIREWALL_FILE"; do
        [[ ! -e $path || -f $path ]] || fail "Expected a regular file: $path"
    done
    if [[ -f $UNIT_PATH ]]; then
        if ! grep -Fxq "WorkingDirectory=$APP_DIR" "$UNIT_PATH" || ! grep -Fxq "User=$APP" "$UNIT_PATH"; then
            fail "Existing $UNIT uses a different prefix or user."
        fi
    elif [[ -f $BIN ]]; then
        fail "Unmanaged binary found at $BIN. Check the installation prefix."
    fi
    if $uninstall; then uninstall_service; close_firewall; return; fi
    for cmd in curl python3 runuser sha256sum od tr install mktemp useradd; do
        command -v "$cmd" >/dev/null || fail "Missing command: $cmd"
    done
    select_arch "$(uname -m)"
    if [[ ! -d $APP_DIR ]]; then
        install -d -m 0755 -o root -g root "$APP_DIR"
    fi
    work=$(mktemp -d "$APP_DIR/.install.XXXXXXXX")
    trap cleanup EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM
    if [[ -n $binary ]]; then
        [[ -f $binary ]] || fail "Missing binary: $binary"
        cp -- "$binary" "$work/binary"
        if [[ -z $config && ! -f $CONFIG ]]; then config=$(dirname -- "$binary")/config.json; fi
    elif [[ $access == --private && -z $version && -f $BIN ]]; then
        # Closing public access must also work when GitHub is unavailable.
        cp -- "$BIN" "$work/binary"
    else
        download
    fi
    check_binary "$work/binary"
    prepare_service
    prepare_config
    preflight
    activate
    echo "$UNIT is running and enabled at boot. Configuration: $CONFIG"
    if [[ $host == 0.0.0.0 ]]; then
        if [[ $access == --public || -f $FIREWALL_FILE ]]; then open_firewall; fi
        echo "Health: $scheme://SERVER_IP:$port/healthz"
        echo "If behind NAT or a provider firewall, allow TCP $port to the server IPv4 address."
        echo "Return to localhost: sudo bash install.sh --prefix $APP_DIR --private"
    else
        close_firewall
        echo "Health: $scheme://$host:$port/healthz"
        if [[ $host == 127.0.0.1 ]]; then
            echo "SSH from your computer: ssh -N -L 127.0.0.1:18889:127.0.0.1:$port USER@SERVER"
            echo "Then browse to $scheme://127.0.0.1:18889/healthz"
        fi
    fi
    echo "Logs: sudo journalctl -u $UNIT -f"
}

if [[ ${BASH_SOURCE[0]:-} == "$0" || -z ${BASH_SOURCE[0]:-} ]]; then
    main "$@"
fi
