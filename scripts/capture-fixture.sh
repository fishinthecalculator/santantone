#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 Giacomo Leidi
# SPDX-License-Identifier: AGPL-3.0-or-later
#
# Record the parser fixtures in internal/sources/testdata: one search page
# per platform, rendered with the daemon's browser recipe and gzipped.
# This hits the real sites (three requests, spaced out): run it rarely.
#
# Usage: scripts/capture-fixture.sh [SANTANTONE-BINARY]

set -euo pipefail

bin=${1:-santantone}
out=$(dirname "$0")/../internal/sources/testdata
mkdir -p "$out"
profile=$(mktemp -d)
trap 'rm -rf "$profile"' EXIT

declare -A urls=(
  [immobiliare]='https://www.immobiliare.it/affitto-case/bologna-provincia/?criterio=dataModifica&ordine=desc'
  [idealista]='https://www.idealista.it/affitto-case/bologna-provincia/?ordine=pubblicazione-desc'
  [casa]='https://www.casa.it/srp/?tr=affitto&propertyTypeGroup=casa&q=924479fd&sortType=date-desc'
)

first=1
for name in immobiliare idealista casa; do
  if [ -z "$first" ]; then sleep 30; fi
  first=
  echo "capturing $name" >&2
  "$bin" capture --profile "$profile" "${urls[$name]}" | gzip -9n > "$out/$name.html.gz"
done
