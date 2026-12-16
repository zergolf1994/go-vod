#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
mkdir -p testdata/generated
ffmpeg -hide_banner -loglevel error -f lavfi -i 'testsrc2=size=160x90:rate=25:duration=8' -f lavfi -i 'sine=frequency=440:sample_rate=48000:duration=8' -c:v libx264 -pix_fmt yuv420p -g 50 -bf 3 -c:a aac -b:a 96k -movflags +faststart -y testdata/generated/av.mp4
