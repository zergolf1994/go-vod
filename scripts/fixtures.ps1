$ErrorActionPreference = 'Stop'
$fixtureRoot = Join-Path $PSScriptRoot '../testdata/generated'
New-Item -ItemType Directory -Force -Path $fixtureRoot | Out-Null
& ffmpeg -hide_banner -loglevel error -f lavfi -i 'testsrc2=size=160x90:rate=25:duration=8' -f lavfi -i 'sine=frequency=440:sample_rate=48000:duration=8' -c:v libx264 -pix_fmt yuv420p -g 50 -bf 3 -c:a aac -b:a 96k -movflags +faststart -y (Join-Path $fixtureRoot 'av.mp4')
if ($LASTEXITCODE -ne 0) { throw 'fixture generation failed' }
