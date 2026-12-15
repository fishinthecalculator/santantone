// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

package geo

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"santantone/internal/fetch"
	"santantone/internal/model"
)

// MaxGeocodeKm is how far from the comune centre a geocoded street may lie
// before it is considered a wrong match.
const MaxGeocodeKm = 15

// Cache stores geocoding answers.
type Cache interface {
	GeoLookup(ctx context.Context, query string) (lat, lon float64, found, ok bool, err error)
	GeoStore(ctx context.Context, query string, lat, lon float64, found bool, now time.Time) error
}

// Geocoder turns a free-form address into coordinates.
type Geocoder interface {
	Geocode(ctx context.Context, query string) (lat, lon float64, found bool, err error)
}

// Nominatim queries an OpenStreetMap Nominatim server, at most once per
// second, caching every answer forever.
type Nominatim struct {
	Endpoint  string // default https://nominatim.openstreetmap.org/search
	UserAgent string
	Client    *http.Client
	Cache     Cache

	limiter fetch.Limiter
}

// NewNominatim returns a Nominatim geocoder that identifies as userAgent.
func NewNominatim(userAgent string, cache Cache) *Nominatim {
	return &Nominatim{
		Endpoint:  "https://nominatim.openstreetmap.org/search",
		UserAgent: userAgent,
		Client:    &http.Client{Timeout: 30 * time.Second},
		Cache:     cache,
		limiter:   fetch.Limiter{Min: 1100 * time.Millisecond},
	}
}

// Geocode implements Geocoder.
func (n *Nominatim) Geocode(ctx context.Context, query string) (float64, float64, bool, error) {
	if n.Cache != nil {
		lat, lon, found, ok, err := n.Cache.GeoLookup(ctx, query)
		if err != nil {
			return 0, 0, false, err
		}
		if ok {
			return lat, lon, found, nil
		}
	}
	var lat, lon float64
	var found bool
	err := n.limiter.Do(ctx, func() error {
		var err error
		lat, lon, found, err = n.query(ctx, query)
		return err
	})
	if err != nil {
		return 0, 0, false, err
	}
	if n.Cache != nil {
		if err := n.Cache.GeoStore(ctx, query, lat, lon, found, time.Now()); err != nil {
			return 0, 0, false, err
		}
	}
	return lat, lon, found, nil
}

func (n *Nominatim) query(ctx context.Context, query string) (float64, float64, bool, error) {
	q := url.Values{
		"q":            {query},
		"format":       {"jsonv2"},
		"limit":        {"1"},
		"countrycodes": {"it"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, n.Endpoint+"?"+q.Encode(), nil)
	if err != nil {
		return 0, 0, false, err
	}
	req.Header.Set("User-Agent", n.UserAgent)
	req.Header.Set("Accept-Language", "it")
	resp, err := n.Client.Do(req)
	if err != nil {
		return 0, 0, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, 0, false, fmt.Errorf("nominatim: %s", resp.Status)
	}
	var hits []struct {
		Lat string `json:"lat"`
		Lon string `json:"lon"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&hits); err != nil {
		return 0, 0, false, fmt.Errorf("nominatim: %w", err)
	}
	if len(hits) == 0 {
		return 0, 0, false, nil
	}
	lat, err1 := strconv.ParseFloat(hits[0].Lat, 64)
	lon, err2 := strconv.ParseFloat(hits[0].Lon, 64)
	if err1 != nil || err2 != nil {
		return 0, 0, false, fmt.Errorf("nominatim: bad coordinates %q,%q", hits[0].Lat, hits[0].Lon)
	}
	return lat, lon, true, nil
}

// Resolver attaches comune, altitude and coordinates to listings.
type Resolver struct {
	Comuni   *Comuni
	Geocoder Geocoder // may be nil: no street geocoding
	Logger   *slog.Logger
}

// Resolve fills l's ISTAT code, altitude, province and, when the platform
// gave none, coordinates: the geocoded street if it lies near the comune,
// else the comune centre.  defaultProvince is the searched province.
func (r *Resolver) Resolve(ctx context.Context, l *model.Listing, defaultProvince string) {
	if l.Province == "" {
		l.Province = defaultProvince
	}
	cm := r.Comuni.Lookup(l.Comune, l.Province)
	if cm == nil && l.Address != "" && l.Comune == "" {
		cm = r.Comuni.Lookup(l.Address, l.Province)
	}
	if cm != nil {
		l.Comune = cm.Name
		l.ComuneISTAT = cm.ISTAT
		l.Province = cm.Province
		alt := cm.AltitudeM
		l.AltitudeM = &alt
	}
	if l.Lat != nil && l.Lon != nil {
		if l.GeoPrecision == "" {
			l.GeoPrecision = model.GeoSource
		}
		return
	}
	if cm == nil {
		return // nowhere to put it
	}
	if r.Geocoder != nil && l.Address != "" {
		lat, lon, found, err := r.Geocoder.Geocode(ctx, l.Address+", "+cm.Name)
		switch {
		case err != nil:
			if r.Logger != nil {
				r.Logger.Warn("geocode", "address", l.Address, "comune", cm.Name, "err", err)
			}
		case found && DistanceKm(lat, lon, cm.Lat, cm.Lon) <= MaxGeocodeKm:
			l.Lat, l.Lon = &lat, &lon
			l.GeoPrecision = model.GeoGeocoded
			return
		}
	}
	lat, lon := cm.Lat, cm.Lon
	l.Lat, l.Lon = &lat, &lon
	l.GeoPrecision = model.GeoComune
}
