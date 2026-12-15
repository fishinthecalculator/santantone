<!--
SPDX-FileCopyrightText: 2026 Giacomo Leidi
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Vendored MapLibre GL JS

`maplibre-gl.mjs`, `maplibre-gl-worker.mjs` and `maplibre-gl.css` (MapLibre
GL JS 6.22.0, BSD-3-Clause, which ships only ES modules) go here.  They are not committed: run `make vendor`, or let the Guix package
copy them from `js-maplibre-gl`.  Without them the UI still lists adverts,
but shows no map.
