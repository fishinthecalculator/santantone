// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

package geo

import (
	"context"
	"errors"
	"testing"

	"santantone/data"
	"santantone/internal/model"
)

func comuni(t *testing.T) *Comuni {
	t.Helper()
	c, err := ParseComuni(data.ComuniCSV)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestBundledComuni(t *testing.T) {
	c := comuni(t)
	if c.Len() != 102 {
		t.Errorf("%d comuni, want 102 (55 BO + 47 MO)", c.Len())
	}
	for name, alt := range map[string]int{"Bologna": 54, "Modena": 34, "Fanano": 640, "Lizzano in Belvedere": 640, "Valsamoggia": 93} {
		cm := c.Lookup(name, "")
		if cm == nil {
			t.Errorf("%s not found", name)
			continue
		}
		if cm.AltitudeM != alt {
			t.Errorf("%s: altitude %d, want %d", name, cm.AltitudeM, alt)
		}
	}
}

func TestLookupFolding(t *testing.T) {
	c := comuni(t)
	for _, name := range []string{"SAN LAZZARO DI SAVENA", "san lazzaro di savena", "Bologna (BO)", "Sant'Agata Bolognese", "sant agata bolognese", "Imola - Pedagna"} {
		if c.Lookup(name, "BO") == nil {
			t.Errorf("Lookup(%q) failed", name)
		}
	}
	if c.Lookup("Roma", "") != nil {
		t.Error("Roma should not be found")
	}
}

func TestDistanceKm(t *testing.T) {
	// Bologna–Modena is about 37 km.
	d := DistanceKm(44.4939, 11.3428, 44.6458, 10.9257)
	if d < 33 || d > 41 {
		t.Errorf("Bologna–Modena: %.1f km", d)
	}
}

type fakeGeocoder struct {
	lat, lon float64
	found    bool
	err      error
	queries  []string
}

func (f *fakeGeocoder) Geocode(_ context.Context, q string) (float64, float64, bool, error) {
	f.queries = append(f.queries, q)
	return f.lat, f.lon, f.found, f.err
}

func TestResolve(t *testing.T) {
	c := comuni(t)
	fanano := c.Lookup("Fanano", "")

	t.Run("source coordinates are kept", func(t *testing.T) {
		g := &fakeGeocoder{}
		r := &Resolver{Comuni: c, Geocoder: g}
		l := model.Listing{Comune: "fanano", Lat: model.Ptr(44.2), Lon: model.Ptr(10.8)}
		r.Resolve(context.Background(), &l, "MO")
		if l.Comune != "Fanano" || l.ComuneISTAT != fanano.ISTAT || l.Province != "MO" || *l.AltitudeM != 640 {
			t.Errorf("got %+v", l)
		}
		if l.GeoPrecision != model.GeoSource || len(g.queries) != 0 {
			t.Errorf("precision %q, queries %v", l.GeoPrecision, g.queries)
		}
	})
	t.Run("nearby geocode accepted", func(t *testing.T) {
		g := &fakeGeocoder{lat: fanano.Lat + 0.01, lon: fanano.Lon, found: true}
		r := &Resolver{Comuni: c, Geocoder: g}
		l := model.Listing{Comune: "Fanano", Address: "Via Roma, 1"}
		r.Resolve(context.Background(), &l, "MO")
		if l.GeoPrecision != model.GeoGeocoded || *l.Lat != fanano.Lat+0.01 {
			t.Errorf("got %+v", l)
		}
		if len(g.queries) != 1 || g.queries[0] != "Via Roma, 1, Fanano" {
			t.Errorf("queries %v", g.queries)
		}
	})
	t.Run("far geocode falls back to comune", func(t *testing.T) {
		g := &fakeGeocoder{lat: 45.5, lon: 9.2, found: true} // Milano
		r := &Resolver{Comuni: c, Geocoder: g}
		l := model.Listing{Comune: "Fanano", Address: "Via Roma, 1"}
		r.Resolve(context.Background(), &l, "MO")
		if l.GeoPrecision != model.GeoComune || *l.Lat != fanano.Lat {
			t.Errorf("got %+v", l)
		}
	})
	t.Run("geocoder error falls back to comune", func(t *testing.T) {
		r := &Resolver{Comuni: c, Geocoder: &fakeGeocoder{err: errors.New("down")}}
		l := model.Listing{Comune: "Fanano", Address: "Via Roma, 1"}
		r.Resolve(context.Background(), &l, "MO")
		if l.GeoPrecision != model.GeoComune {
			t.Errorf("got %+v", l)
		}
	})
	t.Run("unknown comune", func(t *testing.T) {
		r := &Resolver{Comuni: c}
		l := model.Listing{Comune: "Atlantide"}
		r.Resolve(context.Background(), &l, "BO")
		if l.Lat != nil || l.AltitudeM != nil || l.Province != "BO" {
			t.Errorf("got %+v", l)
		}
	})
}
