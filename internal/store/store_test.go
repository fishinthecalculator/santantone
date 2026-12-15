// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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

	// Only listing 2 was seen at t1: a full walk then deletes 1 and 3.
	n, err := s.DeleteUnseen(ctx, "casa", "BO", t1)
	if err != nil || n != 2 {
		t.Fatalf("DeleteUnseen = %d, %v", n, err)
	}
	got, _ = s.Listings(ctx, Filter{ShowExcluded: true}, time.Time{})
	if len(got) != 1 || got[0].SourceID != "2" {
		t.Errorf("after DeleteUnseen: %+v", got)
	}
}

func TestExclusion(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	t0 := time.Unix(1_800_000_000, 0)
	s.Upsert(ctx, listing("1", 500, 40, 54), t0)
	s.Upsert(ctx, listing("2", 600, 40, 54), t0)

	if err := s.SetExcluded(ctx, "casa", "1", true); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Listings(ctx, Filter{}, time.Time{})
	if len(got) != 1 || got[0].SourceID != "2" || got[0].Excluded {
		t.Errorf("excluded listing shown: %+v", got)
	}
	got, _ = s.Listings(ctx, Filter{ShowExcluded: true}, time.Time{})
	if len(got) != 2 || !got[0].Excluded || got[1].Excluded {
		t.Errorf("show excluded: %+v", got)
	}
	// A refresh must not undo the user's choice.
	s.Upsert(ctx, listing("1", 450, 40, 54), t0.Add(time.Hour))
	if got, _ := s.Listings(ctx, Filter{}, time.Time{}); len(got) != 1 {
		t.Errorf("upsert cleared the exclusion: %+v", got)
	}
	if err := s.SetExcluded(ctx, "casa", "1", false); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Listings(ctx, Filter{}, time.Time{}); len(got) != 2 {
		t.Errorf("unexcluded listing missing: %+v", got)
	}
	if err := s.SetExcluded(ctx, "casa", "nope", true); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown listing: %v", err)
	}
}

func TestChecks(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	t0 := time.Unix(1_800_000_000, 0)
	for _, id := range []string{"1", "2", "3"} {
		s.Upsert(ctx, listing(id, 500, 40, 54), t0)
	}
	run := t0.Add(time.Hour)
	s.Upsert(ctx, listing("3", 500, 40, 54), run) // met by the run
	s.MarkChecked(ctx, "casa", "1", t0.Add(-time.Hour))

	todo, err := s.Unconfirmed(ctx, "casa", run, 10)
	if err != nil {
		t.Fatal(err)
	}
	// 1 was confirmed longest ago, so it comes first; 3 was met.
	if len(todo) != 2 || todo[0].SourceID != "1" || todo[1].SourceID != "2" || todo[0].URL == "" {
		t.Fatalf("Unconfirmed = %+v", todo)
	}
	if todo, _ := s.Unconfirmed(ctx, "casa", run, 1); len(todo) != 1 {
		t.Errorf("limit ignored: %+v", todo)
	}
	s.MarkChecked(ctx, "casa", "1", run)
	if err := s.Delete(ctx, "casa", "2"); err != nil {
		t.Fatal(err)
	}
	if todo, _ := s.Unconfirmed(ctx, "casa", run, 10); len(todo) != 0 {
		t.Errorf("after check and delete: %+v", todo)
	}
}

// TestMigration opens a database in the original schema, with a gone
// listing, as left by santantone 0.1.0.
func TestMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	for i, gone := range []int{0, 1} {
		if _, err := db.Exec(`INSERT INTO listings (source, source_id, url, title, price_eur, first_seen, last_seen, gone)
VALUES ('casa', ?, 'u', 't', 500, 1, 7, ?)`, fmt.Sprint(i), gone); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.Listings(context.Background(), Filter{ShowExcluded: true}, time.Time{})
	if err != nil || len(got) != 1 || got[0].SourceID != "0" || got[0].Excluded {
		t.Fatalf("migrated listings = %+v, %v", got, err)
	}
	todo, _ := s.Unconfirmed(context.Background(), "casa", time.Unix(8, 0), 10)
	if len(todo) != 1 {
		t.Errorf("checked not initialized from last_seen: %+v", todo)
	}
	s.Close()
	// Reopening must not migrate again.
	if s, err = Open(path); err != nil {
		t.Fatalf("reopen: %v", err)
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
