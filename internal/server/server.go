// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package server serves the web UI and the JSON API.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"santantone/internal/store"
)

// Store is the subset of *store.Store the server needs.
type Store interface {
	Listings(ctx context.Context, f store.Filter, newSince time.Time) ([]store.Result, error)
	LastRun(ctx context.Context, finished bool) (*store.Run, error)
	GetSourceState(ctx context.Context, source string) (store.SourceState, error)
	SetExcluded(ctx context.Context, source, id string, excluded bool) error
}

// Scheduler is the subset of *scheduler.Scheduler the server needs.
type Scheduler interface {
	Trigger() bool
	Running() (bool, time.Time)
}

// Server is the HTTP handler.
type Server struct {
	Store     Store
	Scheduler Scheduler
	Sources   []string // enabled source names
	Web       fs.FS    // index.html, info.html, static files
	Version   string
	Logger    *slog.Logger
}

// Handler returns the HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.page("index.html"))
	mux.HandleFunc("GET /info", s.page("info.html"))
	mux.HandleFunc("GET /weblabels", s.page("weblabels.html"))
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(s.Web)))
	mux.HandleFunc("GET /api/listings", s.listings)
	mux.HandleFunc("GET /api/status", s.status)
	mux.HandleFunc("POST /api/refresh", s.refresh)
	mux.HandleFunc("POST /api/listings/{source}/{id}/exclusion", s.exclusion)
	return securityHeaders(mux)
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("Referrer-Policy", "no-referrer")
		hd.Set("X-Frame-Options", "DENY")
		// MapLibre runs a module worker from /static/vendor and loads the
		// OpenFreeMap style, tiles, glyphs and sprites.
		hd.Set("Content-Security-Policy", "default-src 'self'; "+
			"connect-src 'self' https://tiles.openfreemap.org; "+
			"img-src 'self' data: blob: https://tiles.openfreemap.org; "+
			"worker-src 'self' blob:; style-src 'self' 'unsafe-inline'; "+
			"frame-ancestors 'none'")
		h.ServeHTTP(w, r)
	})
}

func (s *Server) page(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, err := fs.ReadFile(s.Web, name)
		if err != nil {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(b)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.Encode(v)
}

func (s *Server) fail(w http.ResponseWriter, code int, err error) {
	if code >= 500 && s.Logger != nil {
		s.Logger.Error("http", "err", err)
	}
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

// ParseFilter reads listing filters from query parameters.
func ParseFilter(q url.Values) (store.Filter, error) {
	var f store.Filter
	ints := []struct {
		key string
		dst **int
	}{
		{"price_min", &f.PriceMin}, {"price_max", &f.PriceMax},
		{"m2_min", &f.SurfaceMin}, {"m2_max", &f.SurfaceMax},
		{"rooms_min", &f.RoomsMin}, {"rooms_max", &f.RoomsMax},
		{"alt_min", &f.AltMin}, {"alt_max", &f.AltMax},
	}
	for _, p := range ints {
		v := strings.TrimSpace(q.Get(p.key))
		if v == "" {
			continue
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			return f, fmt.Errorf("%s: not an integer: %q", p.key, v)
		}
		*p.dst = &n
	}
	switch p := strings.ToUpper(q.Get("province")); p {
	case "", "BO", "MO":
		f.Province = p
	default:
		return f, fmt.Errorf("province: want BO or MO, got %q", p)
	}
	if src := q.Get("source"); src != "" {
		f.Sources = strings.Split(src, ",")
	}
	switch q.Get("show_excluded") {
	case "", "0", "false":
	case "1", "true", "on":
		f.ShowExcluded = true
	default:
		return f, fmt.Errorf("show_excluded: want true or false")
	}
	f.Limit = 5000
	return f, nil
}

func (s *Server) listings(w http.ResponseWriter, r *http.Request) {
	f, err := ParseFilter(r.URL.Query())
	if err != nil {
		s.fail(w, http.StatusBadRequest, err)
		return
	}
	// "New" means first seen in the latest run, finished or not.
	var newSince time.Time
	if last, err := s.Store.LastRun(r.Context(), false); err == nil && last != nil {
		newSince = last.Started
	}
	items, err := s.Store.Listings(r.Context(), f, newSince)
	if err != nil {
		s.fail(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"count": len(items), "listings": items})
}

// Status is the body of GET /api/status.
type Status struct {
	Version string              `json:"version"`
	Running bool                `json:"running"`
	NextRun time.Time           `json:"next_run,omitzero"`
	LastRun *store.Run          `json:"last_run"`
	Sources []store.SourceState `json:"sources"`
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	running, next := s.Scheduler.Running()
	st := Status{Version: s.Version, Running: running, NextRun: next, Sources: []store.SourceState{}}
	var err error
	if st.LastRun, err = s.Store.LastRun(r.Context(), false); err != nil {
		s.fail(w, http.StatusInternalServerError, err)
		return
	}
	for _, name := range s.Sources {
		ss, err := s.Store.GetSourceState(r.Context(), name)
		if err != nil {
			s.fail(w, http.StatusInternalServerError, err)
			return
		}
		st.Sources = append(st.Sources, ss)
	}
	writeJSON(w, http.StatusOK, st)
}

// sameOrigin refuses cross-site requests.  There is no authentication, so
// this at least stops other web pages from making this daemon hit the
// platforms or change its data.
func sameOrigin(r *http.Request) error {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return fmt.Errorf("cross-site request refused")
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		if u, err := url.Parse(origin); err != nil || u.Host != r.Host {
			return fmt.Errorf("cross-origin request refused")
		}
	}
	return nil
}

func (s *Server) refresh(w http.ResponseWriter, r *http.Request) {
	if err := sameOrigin(r); err != nil {
		s.fail(w, http.StatusForbidden, err)
		return
	}
	started := s.Scheduler.Trigger()
	writeJSON(w, http.StatusAccepted, map[string]bool{"started": started})
}

// exclusion sets whether the user excluded a listing, from a JSON body
// {"excluded": true|false}.
func (s *Server) exclusion(w http.ResponseWriter, r *http.Request) {
	if err := sameOrigin(r); err != nil {
		s.fail(w, http.StatusForbidden, err)
		return
	}
	var body struct {
		Excluded *bool `json:"excluded"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || body.Excluded == nil {
		s.fail(w, http.StatusBadRequest, fmt.Errorf(`want {"excluded": true|false}`))
		return
	}
	err := s.Store.SetExcluded(r.Context(), r.PathValue("source"), r.PathValue("id"), *body.Excluded)
	switch {
	case errors.Is(err, store.ErrNotFound):
		s.fail(w, http.StatusNotFound, err)
	case err != nil:
		s.fail(w, http.StatusInternalServerError, err)
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"excluded": *body.Excluded})
	}
}
