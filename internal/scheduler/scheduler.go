// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package scheduler runs fetches periodically and on demand, one at a time.
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"santantone/internal/fetch"
	"santantone/internal/geo"
	"santantone/internal/model"
	"santantone/internal/store"
)

// Backoff bounds for blocked sources.
const (
	BackoffBase = time.Hour
	BackoffMax  = 24 * time.Hour
)

// NewestFirster is implemented by sources whose search results are
// verified to be sorted by date, newest first.  Only for those may a run
// stop paging at the first already-known advert.
type NewestFirster interface {
	NewestFirst() bool
}

// Store is the subset of *store.Store the scheduler needs.
type Store interface {
	Upsert(ctx context.Context, l model.Listing, now time.Time) (bool, error)
	Known(ctx context.Context, source string, ids []string) (map[string]bool, error)
	MarkGone(ctx context.Context, source, province string, since time.Time) (int64, error)
	StartRun(ctx context.Context, now time.Time) (int64, error)
	EndRun(ctx context.Context, id int64, now time.Time, status, msg string) error
	LastRun(ctx context.Context, finished bool) (*store.Run, error)
	GetSourceState(ctx context.Context, source string) (store.SourceState, error)
	PutSourceState(ctx context.Context, st store.SourceState) error
}

// Config configures a Scheduler.
type Config struct {
	Store    Store
	Fetcher  fetch.Fetcher
	Resolver *geo.Resolver
	Sources  []model.Source
	Searches []model.SearchSpec
	Interval time.Duration
	MaxPages int // per source and search
	Logger   *slog.Logger
	Now      func() time.Time // for tests
}

// Scheduler fetches every source for every search.
type Scheduler struct {
	cfg     Config
	trigger chan struct{}

	mu      sync.Mutex
	running bool
	nextRun time.Time
}

// New returns a Scheduler.
func New(cfg Config) *Scheduler {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.MaxPages <= 0 {
		cfg.MaxPages = 1
	}
	return &Scheduler{cfg: cfg, trigger: make(chan struct{}, 1)}
}

// Trigger asks for a run now.  It returns false, and does nothing, when a
// run is already in progress or pending.
func (s *Scheduler) Trigger() bool {
	s.mu.Lock()
	running := s.running
	s.mu.Unlock()
	if running {
		return false
	}
	select {
	case s.trigger <- struct{}{}:
		return true
	default:
		return false
	}
}

// Running reports whether a run is in progress, and when the next
// periodic one is due.
func (s *Scheduler) Running() (bool, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running, s.nextRun
}

// Loop runs until ctx is done: at start if the last run is older than the
// interval, then every interval, and whenever Trigger is called.
func (s *Scheduler) Loop(ctx context.Context) {
	next := s.cfg.Now()
	if last, err := s.cfg.Store.LastRun(ctx, true); err == nil && last != nil {
		next = last.Started.Add(s.cfg.Interval)
	}
	for {
		s.mu.Lock()
		s.nextRun = next
		s.mu.Unlock()
		wait := max(time.Until(next), 0)
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		case <-s.trigger:
			t.Stop()
		}
		start := s.cfg.Now()
		if err := s.RunOnce(ctx); err != nil && ctx.Err() == nil {
			s.cfg.Logger.Error("run", "err", err)
		}
		next = start.Add(s.cfg.Interval)
	}
}

// RunOnce performs one run over all sources and searches.
func (s *Scheduler) RunOnce(ctx context.Context) error {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return errors.New("a run is already in progress")
	}
	s.running = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.running = false
		s.mu.Unlock()
	}()
	// Free the browser's memory between runs.
	defer func() {
		if err := s.cfg.Fetcher.Close(); err != nil {
			s.cfg.Logger.Warn("close browser", "err", err)
		}
	}()

	start := s.cfg.Now()
	id, err := s.cfg.Store.StartRun(ctx, start)
	if err != nil {
		return err
	}
	s.cfg.Logger.Info("run started", "id", id)

	var failed []string
	ok := 0
	for _, src := range s.cfg.Sources {
		if ctx.Err() != nil {
			break
		}
		if err := s.runSource(ctx, src, start); err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", src.Name(), err))
		} else {
			ok++
		}
	}

	status := "ok"
	switch {
	case ctx.Err() != nil:
		status, failed = "error", append(failed, "interrupted")
	case len(failed) > 0 && ok > 0:
		status = "partial"
	case len(failed) > 0:
		status = "error"
	}
	msg := strings.Join(failed, "; ")
	end := s.cfg.Now()
	// The run must be recorded even if ctx was cancelled.
	if err := s.cfg.Store.EndRun(context.WithoutCancel(ctx), id, end, status, msg); err != nil {
		return err
	}
	s.cfg.Logger.Info("run finished", "id", id, "status", status, "took", end.Sub(start).Round(time.Second), "errors", msg)
	return nil
}

// runSource fetches all searches of one source, honouring its backoff.
func (s *Scheduler) runSource(ctx context.Context, src model.Source, runStart time.Time) error {
	name := src.Name()
	st, err := s.cfg.Store.GetSourceState(ctx, name)
	if err != nil {
		return err
	}
	now := s.cfg.Now()
	if now.Before(st.BlockedUntil) {
		s.cfg.Logger.Info("source in backoff", "source", name, "until", st.BlockedUntil)
		return fmt.Errorf("blocked until %s", st.BlockedUntil.Format(time.DateTime))
	}

	st.LastAttempt = now
	st.Listings = 0
	var errs []string
	blocked := false
	for _, spec := range s.cfg.Searches {
		n, err := s.runSearch(ctx, src, spec, runStart)
		st.Listings += n
		if err == nil {
			continue
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		s.cfg.Logger.Warn("search failed", "source", name, "province", spec.Province, "err", err)
		errs = append(errs, fmt.Sprintf("%s: %v", spec.Province, err))
		if errors.Is(err, fetch.ErrBlocked) {
			// Never insist: stop this source for this run.
			blocked = true
			break
		}
	}

	switch {
	case blocked:
		st.BackoffLevel++
		st.BlockedUntil = s.cfg.Now().Add(BackoffDelay(st.BackoffLevel))
		st.Status = "blocked"
	case len(errs) > 0:
		st.Status = "error"
	default:
		st.Status = "ok"
		st.LastOK = s.cfg.Now()
		st.BackoffLevel = 0
		st.BlockedUntil = time.Time{}
	}
	st.Error = strings.Join(errs, "; ")
	if err := s.cfg.Store.PutSourceState(context.WithoutCancel(ctx), st); err != nil {
		return err
	}
	if st.Error != "" {
		return errors.New(st.Error)
	}
	return nil
}

// BackoffDelay returns the wait after the level-th consecutive block: 1 h,
// 2 h, 4 h … up to 24 h.
func BackoffDelay(level int) time.Duration {
	if level < 1 {
		level = 1
	}
	d := BackoffBase
	for i := 1; i < level && d < BackoffMax; i++ {
		d *= 2
	}
	return min(d, BackoffMax)
}

// runSearch pages through one search of one source.  It returns how many
// listings it stored.
func (s *Scheduler) runSearch(ctx context.Context, src model.Source, spec model.SearchSpec, runStart time.Time) (int, error) {
	name := src.Name()
	newestFirst := false
	if nf, ok := src.(NewestFirster); ok {
		newestFirst = nf.NewestFirst()
	}
	stored := 0
	totalPages := 1
	for page := 1; page <= totalPages; page++ {
		if page > s.cfg.MaxPages {
			s.cfg.Logger.Info("page limit reached", "source", name, "province", spec.Province, "pages", s.cfg.MaxPages, "total", totalPages)
			return stored, nil
		}
		url, err := src.PageURL(spec, page)
		if err != nil {
			return stored, err
		}
		pg, err := s.cfg.Fetcher.Get(ctx, url)
		if err != nil {
			return stored, err
		}
		items, tp, err := src.Parse(pg.HTML)
		if err != nil {
			return stored, fmt.Errorf("page %d: %w", page, err)
		}
		if page == 1 {
			totalPages = max(tp, 1)
		}
		ids := make([]string, len(items))
		for i := range items {
			ids[i] = items[i].SourceID
		}
		known, err := s.cfg.Store.Known(ctx, name, ids)
		if err != nil {
			return stored, err
		}
		now := s.cfg.Now()
		for i := range items {
			l := &items[i]
			if s.cfg.Resolver != nil {
				s.cfg.Resolver.Resolve(ctx, l, spec.Province)
			} else if l.Province == "" {
				l.Province = spec.Province
			}
			if _, err := s.cfg.Store.Upsert(ctx, *l, now); err != nil {
				return stored, err
			}
			stored++
		}
		s.cfg.Logger.Info("page", "source", name, "province", spec.Province, "page", page, "of", totalPages, "items", len(items), "known", len(known))
		if len(items) == 0 {
			if page < totalPages {
				// Never mark everything gone because of one odd page.
				return stored, fmt.Errorf("page %d of %d has no listings", page, totalPages)
			}
			break
		}
		if newestFirst && len(known) > 0 {
			// Everything after this point was seen in an earlier run.
			return stored, nil
		}
	}
	// A full walk: whatever was not seen is gone.
	n, err := s.cfg.Store.MarkGone(ctx, name, spec.Province, runStart)
	if err != nil {
		return stored, err
	}
	if n > 0 {
		s.cfg.Logger.Info("gone", "source", name, "province", spec.Province, "count", n)
	}
	return stored, nil
}
