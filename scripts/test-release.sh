#!/usr/bin/env bash
# No network, root or running systemd needed. Run from the source root after a build.
set -euo pipefail
dir=$(realpath -- "${1:-.build/release}")
fail() { echo "Release test failed: $*" >&2; exit 1; }
for f in linux linux-arm64 install.sh install.txt config.json SHA256SUMS; do
    [[ -s $dir/$f ]] || fail "missing $f"
done
(cd "$dir" && sha256sum --check --strict SHA256SUMS)
same() { [[ $(sha256sum < "$1") == "$(sha256sum < "$2")" ]] || fail "mismatch $1 $2"; }
same configs/standalone.example.json "$dir/config.json"
same docs/install.th.md "$dir/install.txt"
bash -n "$dir/install.sh"
grep -q -- '--uninstall' <<< "$(bash "$dir/install.sh" --help)"
for args in '--port 65536' '--port 0' '--private --public' '--version ../broken' '--repo a/b/c' '--binary foo --version v1' '--uninstall --port 1234'; do
    # shellcheck disable=SC2086
    if bash "$dir/install.sh" $args >/dev/null 2>&1; then fail "$args accepted"; fi
done
# Exercise the same selection, download and validation as the installer using a local release.
(
    source "$dir/install.sh"
    parse_args --prefix /tmp/go-vod-test
    CONFIG=/dev/null/go-vod.json
    work=$(mktemp -d)
    trap 'rm -f -- "$work"/{binary,config,sums,copy}; rmdir -- "$work"' EXIT
    fetch() {
        [[ $1 == "https://github.com/example/project/releases/$expected/"* ]] || fail "bad URL $1"
        cp -- "$dir/${1##*/}" "$2"
    }
    repo=example/project
    for arch in x86_64 aarch64; do
        select_arch "$arch"
        version=''
        expected=latest/download
        download
        same "$work/binary" "$dir/$asset"
        check_binary "$work/binary"
        check_sum "$asset" "$work/binary"
        same "$work/config" "$dir/config.json"
        cp "$dir/config.json" "$work/copy"
        check_sum config.json "$work/copy"
        printf 'x' >> "$work/binary"
        if (check_sum "$asset" "$work/binary") 2>/dev/null; then fail "modified binary accepted"; fi
        version=v1.2.3
        expected=download/v1.2.3
        download
        if [[ $arch == aarch64 ]]; then
            if (check_binary "$dir/linux") 2>/dev/null; then fail 'wrong ELF accepted'; fi
        fi
    done
)
# Exercise JSON transformations without changing real accounts or opening any ports.
if command -v python3 >/dev/null; then
    (
        source "$dir/install.sh"
        parse_args
        work=$(mktemp -d)
        mkdir "$work/candidate"
        trap 'rm -f -- "$work"/{candidate/config.json,remote.json,env}; rmdir "$work/candidate" "$work"' EXIT
        config=$dir/config.json
        ENV_FILE=$work/env
        prepare_config
        same "$config" "$work/candidate/config.json"
        parse_args --mode remote
        ENV_FILE=$work/env
        prepare_config
        mv "$work/candidate/config.json" "$work/remote.json"
        parse_args --mode local --public --port 18991
        config=$work/remote.json
        ENV_FILE=$work/env
        prepare_config
        python3 -I - "$work/candidate/config.json" <<'PY'
import json, sys
from pathlib import Path
cfg = json.loads(Path(sys.argv[1]).read_text())
assert cfg["listen"] == "0.0.0.0:18991" and cfg["vod_status"] == ""
assert not cfg.get("allow_direct_url") and not any(x.get("allow_direct_url") for x in cfg["locations"])
assert next(x for x in cfg["locations"] if x["location"] == "/mapped/")["vod_hls_skip_gaps"]
PY
        printf 'PORT=1234\n' > "$ENV_FILE"
        if (prepare_config) 2>/dev/null; then fail 'PORT conflict was ignored'; fi
    )
fi
echo 'Release checks passed'
