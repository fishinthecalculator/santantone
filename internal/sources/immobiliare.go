// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

package sources

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"santantone/internal/model"
)

// Immobiliare reads the Next.js data embedded in immobiliare.it search pages.
type Immobiliare struct{}

const immobiliareBase = "https://www.immobiliare.it"

var immobiliareProvinces = map[string]string{
	"BO": "bologna-provincia",
	"MO": "modena-provincia",
}

func (Immobiliare) Name() string { return "immobiliare" }

func (Immobiliare) PageURL(spec model.SearchSpec, page int) (string, error) {
	slug, ok := immobiliareProvinces[spec.Province]
	if !ok {
		return "", fmt.Errorf("immobiliare: unsupported province %q", spec.Province)
	}
	q := url.Values{}
	set := func(k string, v *int) {
		if v != nil {
			q.Set(k, strconv.Itoa(*v))
		}
	}
	set("prezzoMinimo", spec.PriceMin)
	set("prezzoMassimo", spec.PriceMax)
	set("superficieMinima", spec.SurfaceMin)
	set("superficieMassima", spec.SurfaceMax)
	set("localiMinimo", spec.RoomsMin)
	set("localiMassimo", spec.RoomsMax)
	q.Set("criterio", "dataModifica")
	q.Set("ordine", "desc")
	if page > 1 {
		q.Set("pag", strconv.Itoa(page))
	}
	return fmt.Sprintf("%s/affitto-case/%s/?%s", immobiliareBase, slug, q.Encode()), nil
}

type immobiliareData struct {
	Props struct {
		PageProps struct {
			DehydratedState struct {
				Queries []struct {
					State struct {
						Data json.RawMessage `json:"data"`
					} `json:"state"`
				} `json:"queries"`
			} `json:"dehydratedState"`
		} `json:"pageProps"`
	} `json:"props"`
}

type immobiliareResults struct {
	Count    *int `json:"count"`
	MaxPages int  `json:"maxPages"`
	Results  []struct {
		RealEstate struct {
			ID    flexString `json:"id"`
			Title string     `json:"title"`
			Price struct {
				Value flexFloat `json:"value"`
			} `json:"price"`
			Properties []struct {
				Surface flexString `json:"surface"`
				Rooms   flexString `json:"rooms"`
				Floor   *struct {
					Abbreviation flexString `json:"abbreviation"`
					Value        flexString `json:"value"`
				} `json:"floor"`
				Location struct {
					Address   flexString `json:"address"`
					City      flexString `json:"city"`
					Province  flexString `json:"province"`
					Latitude  flexFloat  `json:"latitude"`
					Longitude flexFloat  `json:"longitude"`
				} `json:"location"`
			} `json:"properties"`
		} `json:"realEstate"`
		Seo struct {
			URL string `json:"url"`
		} `json:"seo"`
	} `json:"results"`
}

func (Immobiliare) Parse(page []byte) ([]model.Listing, int, error) {
	script, err := scriptByID(page, "__NEXT_DATA__")
	if err != nil {
		return nil, 0, fmt.Errorf("immobiliare: %w", err)
	}
	var data immobiliareData
	if err := json.Unmarshal(script, &data); err != nil {
		return nil, 0, fmt.Errorf("immobiliare: __NEXT_DATA__: %w", err)
	}
	// The search results are the first query whose data has "results".
	var res *immobiliareResults
	for _, q := range data.Props.PageProps.DehydratedState.Queries {
		var r immobiliareResults
		if json.Unmarshal(q.State.Data, &r) == nil && (r.Results != nil || r.Count != nil) {
			res = &r
			break
		}
	}
	if res == nil {
		return nil, 0, fmt.Errorf("immobiliare: search results: %w", errNoData)
	}

	items := make([]model.Listing, 0, len(res.Results))
	for _, r := range res.Results {
		re := r.RealEstate
		if re.ID == "" || !re.Price.Value.Valid || re.Price.Value.V <= 0 || len(re.Properties) == 0 {
			continue // e.g. "prezzo su richiesta"
		}
		p := re.Properties[0]
		l := model.Listing{
			Source:   "immobiliare",
			SourceID: string(re.ID),
			URL:      absURL(immobiliareBase, r.Seo.URL),
			Title:    re.Title,
			PriceEUR: int(re.Price.Value.V),
			Comune:   strings.TrimSpace(string(p.Location.City)),
			Province: provinceCode(string(p.Location.Province)),
			Address:  strings.TrimSpace(string(p.Location.Address)),
			Lat:      p.Location.Latitude.Ptr(),
			Lon:      p.Location.Longitude.Ptr(),
		}
		if l.URL == "" {
			l.URL = fmt.Sprintf("%s/annunci/%s/", immobiliareBase, re.ID)
		}
		l.SurfaceM2 = leadingIntPtr(string(p.Surface))
		l.Rooms = leadingIntPtr(string(p.Rooms))
		if p.Floor != nil {
			l.FloorRaw = string(p.Floor.Value)
			if l.FloorRaw == "" {
				l.FloorRaw = string(p.Floor.Abbreviation)
			}
			l.Floor = NormalizeFloor(string(p.Floor.Abbreviation))
			if l.Floor == nil {
				l.Floor = NormalizeFloor(string(p.Floor.Value))
			}
		}
		if l.Lat != nil && l.Lon != nil {
			l.GeoPrecision = model.GeoSource
		}
		items = append(items, l)
	}
	return items, res.MaxPages, nil
}

// provinceCode maps a province name or code to its two-letter code, or ""
// when unknown.
func provinceCode(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "bo", "bologna":
		return "BO"
	case "mo", "modena":
		return "MO"
	}
	return ""
}

// NewestFirst reports that results are sorted by last modification, newest
// first (criterio=dataModifica&ordine=desc).
func (Immobiliare) NewestFirst() bool { return true }
