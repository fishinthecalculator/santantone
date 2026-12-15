// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package data embeds the bundled data files.
package data

import _ "embed"

// ComuniCSV lists the comuni of the provinces of Bologna and Modena with
// their altitude, generated from Wikidata by scripts/gen-comuni.sh.
//
//go:embed comuni.csv
var ComuniCSV []byte
