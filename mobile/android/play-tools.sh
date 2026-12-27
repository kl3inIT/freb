#!/usr/bin/env bash
# Installs the two tools that check and upload a Google Play bundle into the directory given, each pinned by the
# SHA-256 its release publishes (docs/runbooks/google-play.md):
#   gplay      tamtom/play-console-cli, MIT: offline preflight of the bundle, and the upload to a track
#   greenlight RevylAI/greenlight, MIT: Google Play policy scan of the bundle
# Linux x86-64 only, as GitHub's ubuntu runners are.
set -euo pipefail

bin=${1:?usage: play-tools.sh <directory>}

gplay_version=v1.1.0
gplay_sha256=717138f0de3bc66fad169b5174c2349dcc40fcca998c5476cf2dea0a502d8138
greenlight_version=0.2.0
greenlight_sha256=1e075a588a3b7968de903e53d904cabc983904dadb76906cb5aa149acf07dfff

mkdir -p "$bin"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

curl -fsSL -o "$work/gplay" \
  "https://github.com/tamtom/play-console-cli/releases/download/$gplay_version/gplay-linux-amd64"
echo "$gplay_sha256  $work/gplay" | sha256sum -c --quiet
install -m 0755 "$work/gplay" "$bin/gplay"

curl -fsSL -o "$work/greenlight.tar.gz" \
  "https://github.com/RevylAI/greenlight/releases/download/v$greenlight_version/greenlight_${greenlight_version}_linux_amd64.tar.gz"
echo "$greenlight_sha256  $work/greenlight.tar.gz" | sha256sum -c --quiet
tar -xzf "$work/greenlight.tar.gz" -C "$work" greenlight
install -m 0755 "$work/greenlight" "$bin/greenlight"
