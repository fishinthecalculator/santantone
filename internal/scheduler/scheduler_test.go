// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

package scheduler

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"santantone/internal/fetch"
	"santantone/internal/model"
	"santantone/internal/store"
)

// fakeSource serves pages of ids: page n of URL "fake://P/n" holds ids
// pages[n-1].
type fakeSource struct {
	pages  [][]string
	newest bool
	closed map[string]bool // adverts closed on the platform
}

func (fakeSource) Name() string { return "fake" }

func (fakeSource) PageURL(spec model.SearchSpec, page int) (string, error) {
	return fmt.Sprintf("fake://%s/%d", spec.Province, page), nil
}

func (f fakeSource) Parse(html []byte) ([]model.Listing, int, error) {
	var out []model.Listing
	for _, id := range strings.Fields(string(html)) {
		out = append(out, model.Listing{Source: "fake", SourceID: id, URL: "https://x/" + id, Title: id, PriceEUR: 100})
	}
	return out, len(f.pages), nil
}

func (f fakeSource) NewestFirst() bool { return f.newest }

func (f fakeSource) AdvertClosed(id string, _ model.Page) bool { return f.closed[id] }

type fakeFetcher struct {
	src     *fakeSource
	blocked bool
	got     []string
}

func (f *fakeFetcher) Get(_ context.Context, url string) (model.Page, error) {
	f.got = append(f.got, url)
	if f.blocked {
		return model.Page{}, fmt.Errorf("%s: %w", url, fetch.ErrBlocked)
	}
	if strings.HasPrefix(url, "https://x/") { // an advert
		return model.Page{URL: url, Status: 200}, nil
	}
	n, _ := strconv.Atoi(url[strings.LastIndexByte(url, '/')+1:])
	return model.Page{URL: url, Status: 200, HTML: []byte(strings.Join(f.src.pages[n-1], " "))}, nil
}

// adverts returns the advert URLs among the fetched ones.
func (f *fakeFetcher) adverts() []string {
	var out []string
	for _, u := range f.got {
		if strings.HasPrefix(u, "https://x/") {
			out = append(out, strings.TrimPrefix(u, "https://x/"))
		}
	}
	return out
}

func (f *fakeFetcher) Close() error { return nil }

func setup(t *testing.T, src *fakeSource, maxPages int, maxChecks ...int) (*Scheduler, *fakeFetcher, *store.Store, *time.Time) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	now := time.Unix(1_800_000_000, 0)
	f := &fakeFetcher{src: src}
	s := New(Config{
		Store:     db,
		Fetcher:   f,
		Sources:   []model.Source{src},
		Searches:  []model.SearchSpec{{Province: "BO"}},
		Interval:  time.Hour,
		MaxPages:  maxPages,
		MaxChecks: append(maxChecks, 0)[0],
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:       func() time.Time { return now },
	})
	return s, f, db, &now
}

func count(t *testing.T, db *store.Store) int {
	t.Helper()
	got, err := db.Listings(context.Background(), store.Filter{ShowExcluded: true}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	return len(got)
}

func TestFullWalkDeletesClosed(t *testing.T) {
	src := &fakeSource{pages: [][]string{{"a", "b"}, {"c", "d"}}}
	s, f, db, now := setup(t, src, 10)
	ctx := context.Background()
	if err := s.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.got) != 2 || count(t, db) != 4 {
		t.Fatalf("fetched %v, %d listings", f.got, count(t, db))
	}
	// "b" disappears; casa-like source (not newest first) walks all pages.
	src.pages = [][]string{{"a", "c"}, {"d"}}
	*now = now.Add(time.Hour)
	f.got = nil
	if err := s.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if count(t, db) != 3 {
		t.Errorf("after full walk: %d listings, want 3", count(t, db))
	}
	st, _ := db.GetSourceState(ctx, "fake")
	if st.Status != "ok" || st.Listings != 3 {
		t.Errorf("state %+v", st)
	}
	r, _ := db.LastRun(ctx, true)
	if r.Status != "ok" {
		t.Errorf("run %+v", r)
	}
}

func TestStopAtKnownWhenNewestFirst(t *testing.T) {
	src := &fakeSource{pages: [][]string{{"a", "b"}, {"c", "d"}, {"e"}}, newest: true}
	s, f, db, now := setup(t, src, 10)
	ctx := context.Background()
	s.RunOnce(ctx)
	src.pages = [][]string{{"z", "a"}, {"b", "c"}, {"d", "e"}}
	*now = now.Add(time.Hour)
	f.got = nil
	s.RunOnce(ctx)
	if len(f.got) != 1 {
		t.Errorf("fetched %v, want only page 1", f.got)
	}
	// An early stop is no full walk: nothing may be deleted.
	if count(t, db) != 6 {
		t.Errorf("%d listings, want 6", count(t, db))
	}
}

func TestMaxPages(t *testing.T) {
	src := &fakeSource{pages: [][]string{{"a"}, {"b"}, {"c"}}}
	s, f, db, now := setup(t, src, 2)
	ctx := context.Background()
	s.RunOnce(ctx)
	if len(f.got) != 2 {
		t.Errorf("fetched %v, want 2 pages", f.got)
	}
	// A capped walk is no full walk either.
	src.pages = [][]string{{"x"}, {"y"}, {"z"}}
	*now = now.Add(time.Hour)
	s.RunOnce(ctx)
	if count(t, db) != 4 {
		t.Errorf("%d listings, want 4", count(t, db))
	}
}

func TestBlockedBackoff(t *testing.T) {
	src := &fakeSource{pages: [][]string{{"a"}}}
	s, f, db, now := setup(t, src, 10)
	ctx := context.Background()
	f.blocked = true
	s.RunOnce(ctx)
	st, _ := db.GetSourceState(ctx, "fake")
	if st.Status != "blocked" || st.BackoffLevel != 1 || !st.BlockedUntil.Equal(now.Add(time.Hour)) {
		t.Fatalf("state %+v", st)
	}
	if r, _ := db.LastRun(ctx, true); r.Status != "error" {
		t.Errorf("run %+v", r)
	}
	// Inside the backoff window, no request at all.
	f.got = nil
	*now = now.Add(30 * time.Minute)
	s.RunOnce(ctx)
	if len(f.got) != 0 {
		t.Errorf("fetched during backoff: %v", f.got)
	}
	// After it, blocked again: the delay doubles.
	*now = now.Add(time.Hour)
	s.RunOnce(ctx)
	st, _ = db.GetSourceState(ctx, "fake")
	if st.BackoffLevel != 2 || !st.BlockedUntil.Equal(now.Add(2*time.Hour)) {
		t.Errorf("state %+v", st)
	}
	// Unblocked: back to normal.
	f.blocked = false
	*now = now.Add(3 * time.Hour)
	s.RunOnce(ctx)
	st, _ = db.GetSourceState(ctx, "fake")
	if st.Status != "ok" || st.BackoffLevel != 0 || !st.BlockedUntil.IsZero() {
		t.Errorf("state %+v", st)
	}
}

func TestBackoffDelay(t *testing.T) {
	want := []time.Duration{time.Hour, 2 * time.Hour, 4 * time.Hour, 8 * time.Hour, 16 * time.Hour, 24 * time.Hour, 24 * time.Hour}
	for i, w := range want {
		if got := BackoffDelay(i + 1); got != w {
			t.Errorf("BackoffDelay(%d) = %v, want %v", i+1, got, w)
		}
	}
}

func TestTriggerIgnoredWhileRunning(t *testing.T) {
	s, _, _, _ := setup(t, &fakeSource{pages: [][]string{{"a"}}}, 1)
	if !s.Trigger() {
		t.Fatal("first trigger refused")
	}
	if s.Trigger() {
		t.Error("second pending trigger accepted")
	}
	s.mu.Lock()
	s.running = true
	s.mu.Unlock()
	<-s.trigger
	if s.Trigger() {
		t.Error("trigger accepted while running")
	}
}

func TestCheckClosed(t *testing.T) {
	src := &fakeSource{pages: [][]string{{"a", "b", "c"}, {"d"}}, newest: true}
	s, f, db, now := setup(t, src, 1, 2)
	ctx := context.Background()
	s.RunOnce(ctx) // stores a, b, c; nothing to check yet
	if len(f.adverts()) != 0 {
		t.Fatalf("checked new listings: %v", f.adverts())
	}
	// Next run meets only z and a (known: early stop), so b and c are
	// checked; c was closed on the platform.
	src.pages = [][]string{{"z", "a"}, {"b", "c"}}
	src.closed = map[string]bool{"c": true}
	*now = now.Add(time.Hour)
	f.got = nil
	s.RunOnce(ctx)
	if got := f.adverts(); len(got) != 2 || got[0] != "b" || got[1] != "c" {
		t.Errorf("checked %v, want [b c]", got)
	}
	if count(t, db) != 3 { // z, a, b
		t.Errorf("%d listings, want 3", count(t, db))
	}
	// Each run checks again what it did not meet (c is gone for good).
	*now = now.Add(time.Hour)
	f.got = nil
	src.pages = [][]string{{"z", "a"}}
	s.RunOnce(ctx)
	if got := f.adverts(); len(got) != 1 || got[0] != "b" {
		t.Errorf("checked %v, want [b]", got)
	}
}

func TestCheckClosedBlocked(t *testing.T) {
	src := &fakeSource{pages: [][]string{{"a", "b"}}, newest: true}
	s, f, db, now := setup(t, src, 1, 5)
	ctx := context.Background()
	s.RunOnce(ctx)
	src.pages = [][]string{{"z", "a"}}
	*now = now.Add(time.Hour)
	// Pages work, adverts are blocked.
	s.cfg.Fetcher = &blockAdverts{f}
	s.RunOnce(ctx)
	st, _ := db.GetSourceState(ctx, "fake")
	// Only the checks back off; the searches keep going.
	if st.Status != "ok" || st.BackoffLevel != 0 || st.CheckBackoffLevel != 1 ||
		!st.ChecksBlockedUntil.Equal(now.Add(time.Hour)) {
		t.Errorf("state %+v", st)
	}
	if count(t, db) != 3 {
		t.Errorf("a block deleted listings: %d", count(t, db))
	}
	// Within the check backoff: searches only, no advert page.
	*now = now.Add(30 * time.Minute)
	f.got = nil
	s.RunOnce(ctx)
	if len(f.got) == 0 || len(f.adverts()) != 0 {
		t.Errorf("fetched %v", f.got)
	}
	// After it, checks resume; they succeed and the backoff resets.
	*now = now.Add(time.Hour)
	f.got = nil
	s.cfg.Fetcher = f
	s.RunOnce(ctx)
	st, _ = db.GetSourceState(ctx, "fake")
	if len(f.adverts()) == 0 || st.CheckBackoffLevel != 0 || !st.ChecksBlockedUntil.IsZero() {
		t.Errorf("after backoff: checked %v, state %+v", f.adverts(), st)
	}
}

type blockAdverts struct{ *fakeFetcher }

func (b *blockAdverts) Get(ctx context.Context, url string) (model.Page, error) {
	if strings.HasPrefix(url, "https://x/") {
		return model.Page{}, fmt.Errorf("%s: %w", url, fetch.ErrBlocked)
	}
	return b.fakeFetcher.Get(ctx, url)
}
