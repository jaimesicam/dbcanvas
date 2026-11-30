#!/usr/bin/env bash
# Checks every documentation link in Cluster Cadet's content packs: the page must answer 200
# (after redirects), and a #fragment must name an id on that page. Run by the
# clustercadet-docs workflow every week and on changes to the packs; needs network access.
#
#   scripts/clustercadet-docs-links.sh [packs dir]    (default clustercadet/packs)
set -euo pipefail
dir="${1:-clustercadet/packs}"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

grep -rhoE 'https://[A-Za-z0-9./_#?=%~+-]+' "$dir" --include='*.yaml' | sed -E 's/[.,]+$//' \
  | grep -vE '^https://[0-9.]+(/|:|$)' | sort -u > "$tmp/urls"
echo "$(wc -l < "$tmp/urls" | tr -d ' ') links in $dir"

fail=0
declare -A got
while IFS= read -r url; do
  base="${url%%#*}"
  frag=""
  [[ "$url" == *#* ]] && frag="${url#*#}"
  key="$(printf '%s' "$base" | md5sum | cut -c1-16)"
  if [[ -z "${got[$key]:-}" ]]; then
    code="$(curl -sSL --retry 2 --max-time 30 -A 'clustercadet-docs-links' -o "$tmp/$key" -w '%{http_code}' "$base" || echo 000)"
    got[$key]="$code"
  fi
  code="${got[$key]}"
  if [[ "$code" != 200 ]]; then
    echo "BROKEN ($code) $url"
    fail=1
    continue
  fi
  if [[ -n "$frag" ]] && ! grep -qE "id=\"?${frag}\"?[ >]" "$tmp/$key"; then
    echo "NO ANCHOR #$frag on $base"
    fail=1
  fi
done < "$tmp/urls"

if [[ $fail -ne 0 ]]; then
  echo "Some links are broken: fix them in the packs (a moved page usually has a new URL on kubernetes.io)."
  exit 1
fi
echo "all links answer"
