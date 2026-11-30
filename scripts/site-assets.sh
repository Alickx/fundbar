#!/usr/bin/env bash
# Regenerate the screenshots the website shows, from demo holdings.
# The promo fixture never reads the user's funds.json; only cached market data.
set -euo pipefail
cd "$(dirname "$0")/.."

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
go build -o "$tmp/promo" ./tools/promo
go build -o "$tmp/shot" ./tools/shot
"$tmp/promo" -fixture "$tmp/data"

mkdir -p site/assets
# Existing main window / menu bar panel artwork, converted to WebP.
cwebp -quiet -q 90 -metadata none docs/promo/main-dark.png  -o site/assets/main-dark.webp
cwebp -quiet -q 90 -metadata none docs/promo/panel-dark.png -o site/assets/panel-dark.webp

# New states, 2x, demo holdings.
FUNDBAR_DIR="$tmp/data" FUNDBAR_SCALE=2 FUNDBAR_PERIOD=6 \
  "$tmp/shot" "$tmp/fund-dark.png" dark risk 007760
FUNDBAR_DIR="$tmp/data" FUNDBAR_SCALE=2 FUNDBAR_H=960 \
  "$tmp/shot" "$tmp/portfolio-dark.png" dark portfolio
FUNDBAR_DIR="$tmp/data" FUNDBAR_SCALE=2 FUNDBAR_PERIOD=3 \
  "$tmp/shot" "$tmp/recovery-dark.png" dark recovery 007760
FUNDBAR_DIR="$tmp/data" FUNDBAR_SCALE=2 FUNDBAR_PERIOD=3 \
  FUNDBAR_COMPARE=008270,011555,028678 \
  "$tmp/shot" "$tmp/compare-dark.png" dark compare 007760

cwebp -quiet -q 90 -metadata none "$tmp/fund-dark.png"      -o site/assets/fund-dark.webp
cwebp -quiet -q 90 -metadata none "$tmp/portfolio-dark.png" -o site/assets/portfolio-dark.webp
cwebp -quiet -q 90 -metadata none "$tmp/recovery-dark.png"  -o site/assets/recovery-dark.webp
cwebp -quiet -q 90 -metadata none "$tmp/compare-dark.png"   -o site/assets/compare-dark.webp

# 1200×630 share card: crop the hero poster's top margin, keep the title and windows.
ffmpeg -y -loglevel error -i docs/promo/hero-dark.png \
  -vf "crop=3200:1680:0:80,scale=1200:630" -frames:v 1 -q:v 3 site/assets/social.jpg
sips -Z 180 resources/icon.png --out site/assets/icon-180.png >/dev/null
