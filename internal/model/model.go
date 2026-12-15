// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package model holds the platform-independent data model that every
// source normalizes its adverts into.
package model

import "time"

// Geo precision values for Listing.GeoPrecision.
const (
	GeoSource   = "source"   // coordinates given by the platform
	GeoGeocoded = "geocoded" // street geocoded through Nominatim
	GeoComune   = "comune"   // centre of the comune
)

// Listing is one rental advert, normalized.
type Listing struct {
	Source       string    `json:"source"` // "immobiliare" | "idealista" | "casa"
	SourceID     string    `json:"source_id"`
	URL          string    `json:"url"`
	Title        string    `json:"title"`
	PriceEUR     int       `json:"price_eur"` // monthly rent
	SurfaceM2    *int      `json:"surface_m2,omitempty"`
	Rooms        *int      `json:"rooms,omitempty"` // "5+" → 5
	Floor        *string   `json:"floor,omitempty"` // "T", "R", "S", "1".."N"
	FloorRaw     string    `json:"floor_raw,omitempty"`
	Comune       string    `json:"comune"`
	ComuneISTAT  string    `json:"comune_istat,omitempty"`
	Province     string    `json:"province"` // "BO" | "MO"
	Address      string    `json:"address,omitempty"`
	Lat          *float64  `json:"lat,omitempty"`
	Lon          *float64  `json:"lon,omitempty"`
	GeoPrecision string    `json:"geo_precision,omitempty"`
	AltitudeM    *int      `json:"altitude_m,omitempty"`
	FirstSeen    time.Time `json:"first_seen"`
	LastSeen     time.Time `json:"last_seen"`
	Excluded     bool      `json:"excluded"` // hidden by the user
}

// Page is a rendered page.
type Page struct {
	URL    string // after redirects
	Status int    // HTTP status of the main document; 0 if unknown
	HTML   []byte
}

// SearchSpec is a normalized search, built from the configuration.  Nil
// bounds are open.
type SearchSpec struct {
	Province   string `json:"province"` // "BO" | "MO"
	PriceMin   *int   `json:"price_min,omitempty"`
	PriceMax   *int   `json:"price_max,omitempty"`
	SurfaceMin *int   `json:"surface_min,omitempty"`
	SurfaceMax *int   `json:"surface_max,omitempty"`
	RoomsMin   *int   `json:"rooms_min,omitempty"`
	RoomsMax   *int   `json:"rooms_max,omitempty"`
}

// Source is a rental platform.  Implementations are pure: they build URLs
// and parse rendered HTML, and never touch the network.
type Source interface {
	Name() string
	// PageURL builds the platform URL for spec and page n (1-based).
	PageURL(spec SearchSpec, page int) (string, error)
	// Parse extracts listings plus paging info from rendered HTML.
	Parse(html []byte) (items []Listing, totalPages int, err error)
}

// ClosedChecker is implemented by sources that can tell, from the rendered
// page of one of their adverts, whether the advert was closed.
type ClosedChecker interface {
	AdvertClosed(sourceID string, page Page) bool
}

// Ptr returns a pointer to v.
func Ptr[T any](v T) *T { return &v }
