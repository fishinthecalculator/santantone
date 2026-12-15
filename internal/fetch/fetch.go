// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package fetch renders pages in a headless browser.  It is the only
// package that knows about Chromium, so another engine can replace it.
package fetch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"time"

	"santantone/internal/model"
)

// Fetcher renders URLs.
type Fetcher interface {
	// Get returns the rendered page at url.  It fails, wrapping
	// ErrBlocked, when the page is an anti-bot page.
	Get(ctx context.Context, url string) (model.Page, error)
	// Close releases the browser, if any.  The next Get starts a new one.
	Close() error
}

// ErrBlocked is returned (wrapped) when a platform answers with an
// anti-bot page instead of content.
var ErrBlocked = errors.New("blocked by anti-bot protection")

// blockMarkers are substrings of the pages DataDome and Cloudflare serve
// instead of content.
var blockMarkers = [][]byte{
	[]byte("captcha-delivery.com"),
	[]byte("<title>Just a moment"),
	[]byte("<h1>Accesso negato"),
}

// IsBlockPage reports whether html is an anti-bot page.
func IsBlockPage(html []byte) bool {
	for _, m := range blockMarkers {
		if bytes.Contains(html, m) {
			return true
		}
	}
	return false
}

// Limiter spaces requests by at least Min plus a random jitter of 0–50 %,
// with one request in flight at a time.
type Limiter struct {
	Min time.Duration

	mu   sync.Mutex
	last time.Time
}

// Do waits for its turn, then runs f while holding the limiter.
func (l *Limiter) Do(ctx context.Context, f func() error) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.last.IsZero() && l.Min > 0 {
		gap := l.Min + time.Duration(rand.Int64N(int64(l.Min)/2+1))
		if wait := time.Until(l.last.Add(gap)); wait > 0 {
			t := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				t.Stop()
				return ctx.Err()
			case <-t.C:
			}
		}
	}
	defer func() { l.last = time.Now() }()
	return f()
}

// sleep waits for d or until ctx is done.
func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// checkBlocked wraps ErrBlocked when html is an anti-bot page.
func checkBlocked(url string, html []byte) error {
	if IsBlockPage(html) {
		return fmt.Errorf("%s: %w", url, ErrBlocked)
	}
	return nil
}
