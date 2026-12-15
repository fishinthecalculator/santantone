// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package store keeps listings, runs, per-source state and the geocoding
// cache in SQLite.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver

	"santantone/internal/model"
)

// Store is a SQLite database.
type Store struct {
	db *sql.DB
}

// schema is version 0 of the database; migrations upgrade it.
const schema = `
CREATE TABLE IF NOT EXISTS listings (
	source        TEXT NOT NULL,
	source_id     TEXT NOT NULL,
	url           TEXT NOT NULL,
	title         TEXT NOT NULL,
	price_eur     INTEGER NOT NULL,
	surface_m2    INTEGER,
	rooms         INTEGER,
	floor         TEXT,
	floor_raw     TEXT NOT NULL DEFAULT '',
	comune        TEXT NOT NULL DEFAULT '',
	comune_istat  TEXT NOT NULL DEFAULT '',
	province      TEXT NOT NULL DEFAULT '',
	address       TEXT NOT NULL DEFAULT '',
	lat           REAL,
	lon           REAL,
	geo_precision TEXT NOT NULL DEFAULT '',
	altitude_m    INTEGER,
	first_seen    INTEGER NOT NULL,
	last_seen     INTEGER NOT NULL,
	gone          INTEGER NOT NULL DEFAULT 0,  -- dropped by migration 1
	PRIMARY KEY (source, source_id)
);
CREATE INDEX IF NOT EXISTS listings_price ON listings (price_eur);
CREATE TABLE IF NOT EXISTS runs (
	id       INTEGER PRIMARY KEY,
	started  INTEGER NOT NULL,
	ended    INTEGER,
	status   TEXT NOT NULL,  -- running | ok | partial | error
	error    TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS source_state (
	source        TEXT PRIMARY KEY,
	status        TEXT NOT NULL,  -- ok | error | blocked
	error         TEXT NOT NULL DEFAULT '',
	last_attempt  INTEGER NOT NULL DEFAULT 0,
	last_ok       INTEGER NOT NULL DEFAULT 0,
	blocked_until INTEGER NOT NULL DEFAULT 0,
	backoff_level INTEGER NOT NULL DEFAULT 0,
	listings      INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS geocache (
	query   TEXT PRIMARY KEY,
	found   INTEGER NOT NULL,
	lat     REAL,
	lon     REAL,
	created INTEGER NOT NULL
);
`

// Open opens (creating if needed) the database at path.
func Open(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("schema: %w", err)
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	// A crash leaves runs "running" forever; close them.
	if _, err := db.Exec(`UPDATE runs SET status='error', error='interrupted', ended=started WHERE status='running'`); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// migrations upgrade the schema; migrations[i] goes from version i to
// i+1, tracked in PRAGMA user_version.  The base schema is version 0.
var migrations = []string{
	// 1: user exclusions; closed adverts are deleted rather than flagged
	// gone; "checked" is when an advert was last confirmed open.
	`ALTER TABLE listings ADD COLUMN user_excluded INTEGER NOT NULL DEFAULT 0;
	 ALTER TABLE listings ADD COLUMN checked INTEGER NOT NULL DEFAULT 0;
	 UPDATE listings SET checked = last_seen;
	 DELETE FROM listings WHERE gone = 1;
	 ALTER TABLE listings DROP COLUMN gone;
	 ALTER TABLE source_state ADD COLUMN checks_blocked_until INTEGER NOT NULL DEFAULT 0;
	 ALTER TABLE source_state ADD COLUMN check_backoff_level INTEGER NOT NULL DEFAULT 0;
	 ALTER TABLE source_state ADD COLUMN checks_deleted INTEGER NOT NULL DEFAULT 0;`,
}

func migrate(db *sql.DB) error {
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	for ; version < len(migrations); version++ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[version]); err != nil {
			tx.Rollback()
			return fmt.Errorf("to version %d: %w", version+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, version+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func unix(t time.Time) int64 { return t.Unix() }

func fromUnix(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.Unix(v, 0)
}

// Upsert inserts or refreshes l, seen (hence confirmed open) at now.
// first_seen and the user's exclusion are kept for known listings.  It
// reports whether l is new.
func (s *Store) Upsert(ctx context.Context, l model.Listing, now time.Time) (bool, error) {
	var first int64
	err := s.db.QueryRowContext(ctx, `
INSERT INTO listings (source, source_id, url, title, price_eur, surface_m2, rooms, floor, floor_raw,
	comune, comune_istat, province, address, lat, lon, geo_precision, altitude_m, first_seen, last_seen, checked)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT (source, source_id) DO UPDATE SET
	url=excluded.url, title=excluded.title, price_eur=excluded.price_eur,
	surface_m2=excluded.surface_m2, rooms=excluded.rooms, floor=excluded.floor,
	floor_raw=excluded.floor_raw, comune=excluded.comune, comune_istat=excluded.comune_istat,
	province=excluded.province, address=excluded.address, lat=excluded.lat, lon=excluded.lon,
	geo_precision=excluded.geo_precision, altitude_m=excluded.altitude_m,
	last_seen=excluded.last_seen, checked=excluded.checked
RETURNING first_seen`,
		l.Source, l.SourceID, l.URL, l.Title, l.PriceEUR, l.SurfaceM2, l.Rooms, l.Floor, l.FloorRaw,
		l.Comune, l.ComuneISTAT, l.Province, l.Address, l.Lat, l.Lon, l.GeoPrecision, l.AltitudeM,
		unix(now), unix(now), unix(now)).Scan(&first)
	if err != nil {
		return false, err
	}
	return first == unix(now), nil
}

// Known returns which of ids are already stored for source.
func (s *Store) Known(ctx context.Context, source string, ids []string) (map[string]bool, error) {
	known := make(map[string]bool)
	if len(ids) == 0 {
		return known, nil
	}
	args := make([]any, 0, len(ids)+1)
	args = append(args, source)
	for _, id := range ids {
		args = append(args, id)
	}
	q := `SELECT source_id FROM listings WHERE source=? AND source_id IN (?` + strings.Repeat(",?", len(ids)-1) + `)`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		known[id] = true
	}
	return known, rows.Err()
}

// DeleteUnseen deletes the listings of source in province not seen since
// since: their adverts were closed.  Call it only after a full walk of the
// search results.
func (s *Store) DeleteUnseen(ctx context.Context, source, province string, since time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM listings WHERE source=? AND province=? AND last_seen<?`,
		source, province, unix(since))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Delete deletes one listing, whose advert was closed.
func (s *Store) Delete(ctx context.Context, source, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM listings WHERE source=? AND source_id=?`, source, id)
	return err
}

// ToCheck is a listing whose advert should be checked.
type ToCheck struct {
	SourceID string
	URL      string
}

// Unconfirmed returns up to limit listings of source neither seen nor
// checked since since, the longest unconfirmed first.
func (s *Store) Unconfirmed(ctx context.Context, source string, since time.Time, limit int) ([]ToCheck, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT source_id, url FROM listings
WHERE source=? AND last_seen<? AND checked<? ORDER BY checked, source_id LIMIT ?`,
		source, unix(since), unix(since), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ToCheck
	for rows.Next() {
		var c ToCheck
		if err := rows.Scan(&c.SourceID, &c.URL); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// MarkChecked records that the advert of a listing was open at now.
func (s *Store) MarkChecked(ctx context.Context, source, id string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE listings SET checked=? WHERE source=? AND source_id=?`,
		unix(now), source, id)
	return err
}

// ErrNotFound is returned for an unknown listing.
var ErrNotFound = errors.New("no such listing")

// SetExcluded hides (or shows again) a listing in the results.
func (s *Store) SetExcluded(ctx context.Context, source, id string, excluded bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE listings SET user_excluded=? WHERE source=? AND source_id=?`,
		excluded, source, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

// Filter selects listings.  Nil bounds are open.
type Filter struct {
	PriceMin, PriceMax     *int
	SurfaceMin, SurfaceMax *int
	RoomsMin, RoomsMax     *int
	AltMin, AltMax         *int
	Province               string
	Sources                []string
	ShowExcluded           bool // also return listings the user excluded
	Limit                  int
}

// Result is a listing plus presentation flags.
type Result struct {
	model.Listing
	New bool `json:"new"`
}

// Listings returns the listings matching f, cheapest first.  Listings first
// seen at or after newSince are flagged new.
func (s *Store) Listings(ctx context.Context, f Filter, newSince time.Time) ([]Result, error) {
	var where []string
	var args []any
	bound := func(col, op string, v *int) {
		if v != nil {
			where = append(where, col+op+"?")
			args = append(args, *v)
		}
	}
	bound("price_eur", ">=", f.PriceMin)
	bound("price_eur", "<=", f.PriceMax)
	bound("surface_m2", ">=", f.SurfaceMin)
	bound("surface_m2", "<=", f.SurfaceMax)
	bound("rooms", ">=", f.RoomsMin)
	bound("rooms", "<=", f.RoomsMax)
	bound("altitude_m", ">=", f.AltMin)
	bound("altitude_m", "<=", f.AltMax)
	if f.Province != "" {
		where = append(where, "province=?")
		args = append(args, f.Province)
	}
	if len(f.Sources) > 0 {
		where = append(where, "source IN (?"+strings.Repeat(",?", len(f.Sources)-1)+")")
		for _, src := range f.Sources {
			args = append(args, src)
		}
	}
	if !f.ShowExcluded {
		where = append(where, "user_excluded=0")
	}
	q := `SELECT source, source_id, url, title, price_eur, surface_m2, rooms, floor, floor_raw,
	comune, comune_istat, province, address, lat, lon, geo_precision, altitude_m, first_seen, last_seen, user_excluded
FROM listings`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY price_eur, source, source_id"
	if f.Limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", f.Limit)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Result{}
	for rows.Next() {
		var l model.Listing
		var surface, rooms, alt sql.NullInt64
		var floor sql.NullString
		var lat, lon sql.NullFloat64
		var first, last int64
		if err := rows.Scan(&l.Source, &l.SourceID, &l.URL, &l.Title, &l.PriceEUR, &surface, &rooms,
			&floor, &l.FloorRaw, &l.Comune, &l.ComuneISTAT, &l.Province, &l.Address, &lat, &lon,
			&l.GeoPrecision, &alt, &first, &last, &l.Excluded); err != nil {
			return nil, err
		}
		l.SurfaceM2 = nullInt(surface)
		l.Rooms = nullInt(rooms)
		l.AltitudeM = nullInt(alt)
		if floor.Valid {
			l.Floor = &floor.String
		}
		if lat.Valid && lon.Valid {
			l.Lat, l.Lon = &lat.Float64, &lon.Float64
		}
		l.FirstSeen, l.LastSeen = fromUnix(first), fromUnix(last)
		out = append(out, Result{Listing: l, New: !newSince.IsZero() && !l.FirstSeen.Before(newSince)})
	}
	return out, rows.Err()
}

func nullInt(v sql.NullInt64) *int {
	if !v.Valid {
		return nil
	}
	n := int(v.Int64)
	return &n
}

// Run is one fetch run.
type Run struct {
	ID      int64     `json:"id"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitzero"`
	Status  string    `json:"status"`
	Error   string    `json:"error,omitempty"`
}

// StartRun records a new running run.
func (s *Store) StartRun(ctx context.Context, now time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO runs (started, status) VALUES (?, 'running')`, unix(now))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// EndRun closes run id with status and message.
func (s *Store) EndRun(ctx context.Context, id int64, now time.Time, status, msg string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE runs SET ended=?, status=?, error=? WHERE id=?`, unix(now), status, msg, id)
	return err
}

// LastRun returns the latest run, or nil if there is none.  With finished,
// only completed runs count.
func (s *Store) LastRun(ctx context.Context, finished bool) (*Run, error) {
	q := `SELECT id, started, COALESCE(ended, 0), status, error FROM runs`
	if finished {
		q += ` WHERE status != 'running'`
	}
	q += ` ORDER BY id DESC LIMIT 1`
	var r Run
	var started, ended int64
	err := s.db.QueryRowContext(ctx, q).Scan(&r.ID, &started, &ended, &r.Status, &r.Error)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.Started, r.Ended = fromUnix(started), fromUnix(ended)
	return &r, nil
}

// SourceState is the fetch health of one source.
type SourceState struct {
	Source       string    `json:"source"`
	Status       string    `json:"status"` // ok | error | blocked
	Error        string    `json:"error,omitempty"`
	LastAttempt  time.Time `json:"last_attempt,omitzero"`
	LastOK       time.Time `json:"last_ok,omitzero"`
	BlockedUntil time.Time `json:"blocked_until,omitzero"`
	BackoffLevel int       `json:"backoff_level"`
	Listings     int       `json:"listings"` // listings seen in the last attempt
	// Advert checks back off on their own, so that a captcha on an advert
	// page does not stop the searches.
	ChecksBlockedUntil time.Time `json:"checks_blocked_until,omitzero"`
	CheckBackoffLevel  int       `json:"check_backoff_level"`
	ChecksDeleted      int       `json:"checks_deleted"` // closed adverts found in the last attempt
}

// GetSourceState returns the state of source; a never-run source has an
// empty status.
func (s *Store) GetSourceState(ctx context.Context, source string) (SourceState, error) {
	st := SourceState{Source: source}
	var attempt, ok, blocked, checksBlocked int64
	err := s.db.QueryRowContext(ctx, `SELECT status, error, last_attempt, last_ok, blocked_until, backoff_level, listings,
	checks_blocked_until, check_backoff_level, checks_deleted
FROM source_state WHERE source=?`, source).Scan(&st.Status, &st.Error, &attempt, &ok, &blocked, &st.BackoffLevel, &st.Listings,
		&checksBlocked, &st.CheckBackoffLevel, &st.ChecksDeleted)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	st.LastAttempt, st.LastOK, st.BlockedUntil = fromUnix(attempt), fromUnix(ok), fromUnix(blocked)
	st.ChecksBlockedUntil = fromUnix(checksBlocked)
	return st, err
}

// PutSourceState saves st.
func (s *Store) PutSourceState(ctx context.Context, st SourceState) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO source_state (source, status, error, last_attempt, last_ok, blocked_until, backoff_level, listings,
	checks_blocked_until, check_backoff_level, checks_deleted)
VALUES (?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT (source) DO UPDATE SET status=excluded.status, error=excluded.error,
	last_attempt=excluded.last_attempt, last_ok=excluded.last_ok, blocked_until=excluded.blocked_until,
	backoff_level=excluded.backoff_level, listings=excluded.listings,
	checks_blocked_until=excluded.checks_blocked_until, check_backoff_level=excluded.check_backoff_level,
	checks_deleted=excluded.checks_deleted`,
		st.Source, st.Status, st.Error, unixOrZero(st.LastAttempt), unixOrZero(st.LastOK),
		unixOrZero(st.BlockedUntil), st.BackoffLevel, st.Listings,
		unixOrZero(st.ChecksBlockedUntil), st.CheckBackoffLevel, st.ChecksDeleted)
	return err
}

func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// GeoLookup returns a cached geocoding answer.  ok is false on a cache miss;
// found is false when the query was cached as having no result.
func (s *Store) GeoLookup(ctx context.Context, query string) (lat, lon float64, found, ok bool, err error) {
	var f int
	var la, lo sql.NullFloat64
	err = s.db.QueryRowContext(ctx, `SELECT found, lat, lon FROM geocache WHERE query=?`, query).Scan(&f, &la, &lo)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, false, false, nil
	}
	if err != nil {
		return 0, 0, false, false, err
	}
	return la.Float64, lo.Float64, f == 1 && la.Valid && lo.Valid, true, nil
}

// GeoStore caches a geocoding answer forever.
func (s *Store) GeoStore(ctx context.Context, query string, lat, lon float64, found bool, now time.Time) error {
	var la, lo any
	if found {
		la, lo = lat, lon
	}
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO geocache (query, found, lat, lon, created) VALUES (?,?,?,?,?)`,
		query, found, la, lo, unix(now))
	return err
}
