// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package sources implements model.Source for each supported platform.
// Adding a platform means one new file implementing model.Source plus a
// line in Registry.
package sources

import (
	"fmt"
	"sort"

	"santantone/internal/model"
)

// Registry holds every known source, by name.
var Registry = map[string]model.Source{
	"immobiliare": Immobiliare{},
	"idealista":   Idealista{},
	"casa":        Casa{},
}

// Names returns the names of all registered sources, sorted.
func Names() []string {
	names := make([]string, 0, len(Registry))
	for n := range Registry {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Lookup returns the sources called names, in order.
func Lookup(names []string) ([]model.Source, error) {
	out := make([]model.Source, 0, len(names))
	for _, n := range names {
		s, ok := Registry[n]
		if !ok {
			return nil, fmt.Errorf("unknown source %q (known: %v)", n, Names())
		}
		out = append(out, s)
	}
	return out, nil
}
