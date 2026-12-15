// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"santantone/internal/model"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func listing(id string, price, m2, alt int) model.Listing {
	return model.Listing{
		Source: "casa", SourceID: id, URL: "https://example.org/" + id, Title: "t" + id,
		PriceEUR: price, SurfaceM2: model.Ptr(m2), Rooms: model.Ptr(2), Province: "BO",
		AltitudeM: model.Ptr(alt), Lat: model.Ptr(44.5), Lon: model.Ptr(11.3),
	}
}

func TestUpsertAndFilter(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	t0 := time.Unix(1_800_000_000, 0)
	for _, l := range []model.Listing{listing("1", 500, 40, 54), listing("2", 900, 80, 640), listing("3", 1500, 120, 300)} {
		isNew, err := s.Upsert(ctx, l, t0)
		if err != nil || !isNew {
			t.Fatalf("upsert %s: new=%v err=%v", l.SourceID, isNew, err)
		}
	}
	// Seen again later with a new price: not new, first_seen kept.
	l := listing("2", 950, 80, 640)
	t1 := t0.Add(time.Hour)
	if isNew, err := s.Upsert(ctx, l, t1); err != nil || isNew {
		t.Fatalf("re-upsert: new=%v err=%v", isNew, err)
	}

	got, err := s.Listings(ctx, Filter{AltMin: model.Ptr(250)}, t1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].SourceID != "2" || got[0].PriceEUR != 950 || got[1].SourceID != "3" {
		t.Fatalf("alt filter: %+v", got)
	}
	if !got[0].FirstSeen.Equal(t0) || !got[0].LastSeen.Equal(t1) || got[0].New {
		t.Errorf("seen times: %+v", got[0])
	}

	got, _ = s.Listings(ctx, Filter{PriceMax: model.Ptr(1000), SurfaceMin: model.Ptr(50)}, time.Time{})
	if len(got) != 1 || got[0].SourceID != "2" {
		t.Errorf("price/m2 filter: %+v", got)
	}

	known, err := s.Known(ctx, "casa", []string{"1", "9", "3"})
	if err != nil || len(known) != 2 || !known["1"] || !known["3"] {
		t.Errorf("Known = %v, %v", known, err)
	}

	// Only listing 2 was seen at t1: a full walk then marks 1 and 3 gone.
	n, err := s.MarkGone(ctx, "casa", "BO", t1)
	if err != nil || n != 2 {
		t.Fatalf("MarkGone = %d, %v", n, err)
	}
	got, _ = s.Listings(ctx, Filter{}, time.Time{})
	if len(got) != 1 {
		t.Errorf("gone listings shown: %+v", got)
	}
	got, _ = s.Listings(ctx, Filter{IncludeGone: true}, time.Time{})
	if len(got) != 3 {
		t.Errorf("include gone: %d listings", len(got))
	}
	// Seen again: back from the dead.
	s.Upsert(ctx, listing("1", 500, 40, 54), t1.Add(time.Hour))
	got, _ = s.Listings(ctx, Filter{}, time.Time{})
	if len(got) != 2 {
		t.Errorf("resurrected listing missing: %+v", got)
	}
}

func TestRunsAndState(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	if r, err := s.LastRun(ctx, false); r != nil || err != nil {
		t.Fatalf("LastRun on empty db = %v, %v", r, err)
	}
	t0 := time.Unix(1_800_000_000, 0)
	id, err := s.StartRun(ctx, t0)
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := s.LastRun(ctx, true); r != nil {
		t.Errorf("running run counted as finished: %+v", r)
	}
	if err := s.EndRun(ctx, id, t0.Add(time.Minute), "ok", ""); err != nil {
		t.Fatal(err)
	}
	r, _ := s.LastRun(ctx, true)
	if r == nil || r.Status != "ok" || !r.Started.Equal(t0) {
		t.Errorf("LastRun = %+v", r)
	}

	st, _ := s.GetSourceState(ctx, "idealista")
	if st.Status != "" {
		t.Errorf("fresh state %+v", st)
	}
	st.Status, st.BackoffLevel, st.BlockedUntil = "blocked", 2, t0.Add(2*time.Hour)
	if err := s.PutSourceState(ctx, st); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetSourceState(ctx, "idealista")
	if got.Status != "blocked" || got.BackoffLevel != 2 || !got.BlockedUntil.Equal(t0.Add(2*time.Hour)) {
		t.Errorf("state = %+v", got)
	}
}

func TestGeoCache(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	if _, _, _, ok, _ := s.GeoLookup(ctx, "q"); ok {
		t.Fatal("hit on empty cache")
	}
	s.GeoStore(ctx, "q", 44.1, 11.2, true, time.Now())
	s.GeoStore(ctx, "none", 0, 0, false, time.Now())
	lat, lon, found, ok, err := s.GeoLookup(ctx, "q")
	if err != nil || !ok || !found || lat != 44.1 || lon != 11.2 {
		t.Errorf("q = %v %v %v %v %v", lat, lon, found, ok, err)
	}
	if _, _, found, ok, _ := s.GeoLookup(ctx, "none"); !ok || found {
		t.Errorf("negative entry: found=%v ok=%v", found, ok)
	}
}
