// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package web embeds the frontend.  web/vendor holds MapLibre GL JS,
// fetched by "make vendor" or copied in by the Guix package.
package web

import "embed"

//go:embed index.html info.html weblabels.html app.js style.css vendor
var FS embed.FS
