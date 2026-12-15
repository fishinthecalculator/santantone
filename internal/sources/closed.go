// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

package sources

import (
	"bytes"
	"strings"

	"santantone/internal/model"
)

// closedMarkers are phrases the platforms show instead of a closed
// advert, lower case.
var closedMarkers = [][]byte{
	[]byte("annuncio non è più disponibile"),
	[]byte("annuncio non e' più disponibile"),
	[]byte("annuncio non più disponibile"),
	[]byte("annuncio è scaduto"),
	[]byte("annuncio scaduto"),
	[]byte("ha disattivato l'annuncio"),
	// idealista, verified on an advert deactivated in 2016 (served as 404).
	[]byte("annuncio non è più pubblicato"),
	[]byte("lo ha disattivato"),
	[]byte("annuncio è stato rimosso"),
	[]byte("immobile non è più disponibile"),
}

// advertClosed tells whether page, the rendered advert id, says that the
// advert was closed: the platform answers 404 or 410, redirects away from
// the advert, or shows a "no longer available" notice.
func advertClosed(id string, page model.Page) bool {
	if page.Status == 404 || page.Status == 410 {
		return true
	}
	if page.Status != 0 && page.Status != 200 {
		// 403, 5xx…: no conclusion; try again later.
		return false
	}
	if page.URL != "" && !strings.Contains(page.URL, id) {
		return true // e.g. sent back to the search results
	}
	lower := bytes.ToLower(page.HTML)
	for _, m := range closedMarkers {
		if bytes.Contains(lower, m) {
			return true
		}
	}
	return false
}

func (Immobiliare) AdvertClosed(id string, page model.Page) bool { return advertClosed(id, page) }
func (Idealista) AdvertClosed(id string, page model.Page) bool   { return advertClosed(id, page) }
func (Casa) AdvertClosed(id string, page model.Page) bool        { return advertClosed(id, page) }
