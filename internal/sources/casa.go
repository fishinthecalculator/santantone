// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

package sources

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"santantone/internal/model"
)

// Casa reads the state that casa.it embeds in its search pages as a JSON
// string literal.
type Casa struct{}

const casaBase = "https://www.casa.it"

// casaProvinces maps provinces to casa.it location hkeys (from
// "resolvedLocations").
var casaProvinces = map[string]string{
	"BO": "924479fd",
	"MO": "c1c1a863",
}

func (Casa) Name() string { return "casa" }

func casaRange(lo, hi *int) string {
	if lo == nil && hi == nil {
		return ""
	}
	var b strings.Builder
	if lo != nil {
		b.WriteString(strconv.Itoa(*lo))
	}
	b.WriteByte('-')
	if hi != nil {
		b.WriteString(strconv.Itoa(*hi))
	}
	return b.String()
}

func (Casa) PageURL(spec model.SearchSpec, page int) (string, error) {
	hkey, ok := casaProvinces[spec.Province]
	if !ok {
		return "", fmt.Errorf("casa: unsupported province %q", spec.Province)
	}
	// Keep the parameter order of the canonical URL in search.pageUrls.srp.
	params := [][2]string{
		{"tr", "affitto"},
		{"propertyTypeGroup", "casa"},
		{"q", hkey},
		{"price", casaRange(spec.PriceMin, spec.PriceMax)},
		{"mq", casaRange(spec.SurfaceMin, spec.SurfaceMax)},
		{"rooms", casaRange(spec.RoomsMin, spec.RoomsMax)},
		{"sortType", "date-desc"},
	}
	if page > 1 {
		params = append(params, [2]string{"page", strconv.Itoa(page)})
	}
	var q []string
	for _, p := range params {
		if p[1] != "" {
			q = append(q, url.QueryEscape(p[0])+"="+url.QueryEscape(p[1]))
		}
	}
	return casaBase + "/srp/?" + strings.Join(q, "&"), nil
}

type casaState struct {
	Search *struct {
		Total     int `json:"total"`
		Paginator struct {
			TotalPages int `json:"totalPages"`
		} `json:"paginator"`
		List []struct {
			ID    flexString `json:"id"`
			URI   string     `json:"uri"`
			Title struct {
				Main       string          `json:"main"`
				Additional json.RawMessage `json:"additional"` // string or list of strings
			} `json:"title"`
			Features struct {
				Mq    flexString `json:"mq"`
				Rooms flexString `json:"rooms"`
				Price struct {
					Value  flexString `json:"value"`
					Marker struct {
						OriginalPrice flexFloat `json:"originalPrice"`
					} `json:"marker"`
				} `json:"price"`
				Level flexString `json:"level"`
			} `json:"features"`
			GeoInfos struct {
				Street   flexString `json:"street"`
				City     flexString `json:"city"`
				Province flexString `json:"province"`
				Lat      flexFloat  `json:"lat"`
				Lon      flexFloat  `json:"lon"`
			} `json:"geoInfos"`
		} `json:"list"`
	} `json:"search"`
}

func (Casa) Parse(page []byte) ([]model.Listing, int, error) {
	i := bytes.Index(page, []byte("__INITIAL_STATE__"))
	if i < 0 {
		return nil, 0, fmt.Errorf("casa: __INITIAL_STATE__: %w", errNoData)
	}
	rest := page[i:]
	j := bytes.Index(rest, []byte("JSON.parse("))
	if j < 0 {
		return nil, 0, fmt.Errorf("casa: JSON.parse: %w", errNoData)
	}
	literal, _, err := decodeJSString(skipSpace(rest[j+len("JSON.parse("):]))
	if err != nil {
		return nil, 0, fmt.Errorf("casa: __INITIAL_STATE__: %w", err)
	}
	var st casaState
	if err := json.Unmarshal([]byte(literal), &st); err != nil {
		return nil, 0, fmt.Errorf("casa: __INITIAL_STATE__: %w", err)
	}
	if st.Search == nil {
		return nil, 0, fmt.Errorf("casa: search: %w", errNoData)
	}

	items := make([]model.Listing, 0, len(st.Search.List))
	for _, a := range st.Search.List {
		f := a.Features
		price := 0
		if f.Price.Marker.OriginalPrice.Valid {
			price = int(f.Price.Marker.OriginalPrice.V)
		}
		if price <= 0 {
			price, _ = leadingInt(string(f.Price.Value))
		}
		if a.ID == "" || price <= 0 {
			continue
		}
		title := a.Title.Main
		if extra := stringOrList(a.Title.Additional); extra != "" {
			title += ", " + extra
		}
		l := model.Listing{
			Source:   "casa",
			SourceID: string(a.ID),
			URL:      absURL(casaBase, a.URI),
			Title:    title,
			PriceEUR: price,
			FloorRaw: string(f.Level),
			Floor:    NormalizeFloor(string(f.Level)),
			Comune:   strings.TrimSpace(string(a.GeoInfos.City)),
			Province: provinceCode(string(a.GeoInfos.Province)),
			Address:  strings.TrimSpace(string(a.GeoInfos.Street)),
			Lat:      a.GeoInfos.Lat.Ptr(),
			Lon:      a.GeoInfos.Lon.Ptr(),
		}
		if l.URL == "" {
			l.URL = fmt.Sprintf("%s/immobili/%s/", casaBase, a.ID)
		}
		l.SurfaceM2 = leadingIntPtr(string(f.Mq))
		l.Rooms = leadingIntPtr(string(f.Rooms))
		if l.Lat != nil && l.Lon != nil {
			l.GeoPrecision = model.GeoSource
		}
		items = append(items, l)
	}
	return items, st.Search.Paginator.TotalPages, nil
}

// NewestFirst reports false: casa.it accepts sortType=date-desc in the URL
// but echoes "relevance" in its client filters, so the order is unverified
// and a run must not stop at the first known advert.
func (Casa) NewestFirst() bool { return false }

// stringOrList decodes a JSON string or list of strings, joined by ", ".
// Anything else yields "".
func stringOrList(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		var parts []string
		for _, p := range list {
			if p = strings.TrimSpace(p); p != "" {
				parts = append(parts, p)
			}
		}
		return strings.Join(parts, ", ")
	}
	return ""
}
