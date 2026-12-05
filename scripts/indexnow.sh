#!/usr/bin/env sh
# 把 sitemap 里的全部 URL 提交给 IndexNow（Bing / Yandex / Naver 共享同一接口）。
# 用法：sh scripts/indexnow.sh
set -eu

HOST="fundbar.alickx.dev"
KEY="f905f0e085543d4a931a459126bd0978"
SITEMAP="https://$HOST/sitemap.xml"

URLS=$(curl -fsS "$SITEMAP" | sed -n 's:.*<loc>\(.*\)</loc>.*:\1:p')
if [ -z "$URLS" ]; then
  echo "sitemap 里没有 URL：$SITEMAP" >&2
  exit 1
fi

PAYLOAD=$(printf '%s\n' "$URLS" | awk '{printf "%s\"%s\"", sep, $0; sep=","}')

printf '提交 %s 个 URL 到 IndexNow：\n%s\n' "$(printf '%s\n' "$URLS" | wc -l | tr -d ' ')" "$URLS"

curl -sS -o /dev/stdout -w 'HTTP %{http_code}\n' \
  -X POST "https://api.indexnow.org/indexnow" \
  -H "Content-Type: application/json; charset=utf-8" \
  -d "{\"host\":\"$HOST\",\"key\":\"$KEY\",\"keyLocation\":\"https://$HOST/$KEY.txt\",\"urlList\":[$PAYLOAD]}"
