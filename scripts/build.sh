#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
exec go run scripts/build.go "$@"
