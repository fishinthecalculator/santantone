// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

// Guix builds in GOPATH mode, where the GODEBUG defaults are those of Go
// 1.20 whatever go.mod says; that disables, among others, the method and
// wildcard patterns of net/http.ServeMux.
//go:debug default=go1.26

package server

import (
	"context"
	"encoding/json"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"santantone/internal/model"
	"santantone/internal/store"
	"santantone/web"
)

type fakeScheduler struct{ triggers int }

func (f *fakeScheduler) Trigger() bool              { f.triggers++; return true }
func (f *fakeScheduler) Running() (bool, time.Time) { return false, time.Time{} }

func newServer(t *testing.T) (http.Handler, *fakeScheduler) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctx := context.Background()
	for i, alt := range []int{54, 640} {
		db.Upsert(ctx, model.Listing{
			Source: "casa", SourceID: string(rune('a' + i)), URL: "https://x", Title: "t",
			PriceEUR: 700 + i*100, Province: "BO", AltitudeM: model.Ptr(alt),
		}, time.Now())
	}
	sch := &fakeScheduler{}
	s := &Server{Store: db, Scheduler: sch, Sources: []string{"casa"}, Web: web.FS, Version: "test"}
	return s.Handler(), sch
}

func TestParseFilter(t *testing.T) {
	f, err := ParseFilter(url.Values{"price_max": {"1200"}, "alt_min": {"300"}, "province": {"mo"}, "include_gone": {"true"}})
	if err != nil {
		t.Fatal(err)
	}
	if *f.PriceMax != 1200 || *f.AltMin != 300 || f.Province != "MO" || !f.IncludeGone || f.PriceMin != nil {
		t.Errorf("filter %+v", f)
	}
	for _, bad := range []url.Values{{"price_max": {"lots"}}, {"province": {"RM"}}, {"include_gone": {"maybe"}}} {
		if _, err := ParseFilter(bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestListingsEndpoint(t *testing.T) {
	h, _ := newServer(t)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/listings?alt_min=300", nil))
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var body struct {
		Count    int            `json:"count"`
		Listings []store.Result `json:"listings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Count != 1 || *body.Listings[0].AltitudeM != 640 {
		t.Errorf("body %+v", body)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/listings?price_min=x", nil))
	if rec.Code != 400 {
		t.Errorf("bad filter: status %d", rec.Code)
	}
}

func TestPages(t *testing.T) {
	h, _ := newServer(t)
	for path, want := range map[string]string{
		"/":              "Aggiorna ora",
		"/info":          "fam troà chèl che 'l me manca",
		"/weblabels":     "jslicense-labels1",
		"/static/app.js": "ES module",
		"/api/status":    `"version":"test"`,
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("GET %s: %d, body lacks %q", path, rec.Code, want)
		}
	}
	// Browsers refuse ES modules served with a non-JavaScript type.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/static/app.js", nil))
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
		t.Errorf("app.js Content-Type %q", ct)
	}
	if mime.TypeByExtension(".mjs") == "" {
		t.Error("no MIME type for .mjs: MapLibre would not load")
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/nope", nil))
	if rec.Code != 404 {
		t.Errorf("GET /nope: %d", rec.Code)
	}
}

func TestRefresh(t *testing.T) {
	h, sch := newServer(t)
	req := httptest.NewRequest("POST", "/api/refresh", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Origin", "http://example.com")
	req.Host = "example.com"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted || sch.triggers != 1 {
		t.Errorf("same-origin refresh: %d, %d triggers", rec.Code, sch.triggers)
	}

	for _, hdr := range []map[string]string{
		{"Sec-Fetch-Site": "cross-site"},
		{"Origin": "https://evil.example"},
	} {
		req := httptest.NewRequest("POST", "/api/refresh", nil)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%v: status %d", hdr, rec.Code)
		}
	}
	if sch.triggers != 1 {
		t.Errorf("cross-site requests triggered runs")
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/refresh", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET /api/refresh: %d", rec.Code)
	}
}
