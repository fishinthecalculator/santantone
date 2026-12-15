// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package geo resolves comuni, their altitude, and street coordinates.
package geo

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// Comune is one Italian municipality.
type Comune struct {
	ISTAT     string
	Name      string
	Province  string // "BO" | "MO"
	Lat, Lon  float64
	AltitudeM int
}

// Comuni indexes comuni by folded name.
type Comuni struct {
	byName map[string][]*Comune
	all    []*Comune
}

// ParseComuni reads "istat,name,province,lat,lon,altitude_m" CSV with a
// header line.
func ParseComuni(data []byte) (*Comuni, error) {
	r := csv.NewReader(bytes.NewReader(data))
	r.Comment = '#'
	c := &Comuni{byName: make(map[string][]*Comune)}
	header := true
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("comuni: %w", err)
		}
		if header {
			header = false
			continue
		}
		if len(rec) != 6 {
			return nil, fmt.Errorf("comuni: %v: want 6 fields", rec)
		}
		lat, err1 := strconv.ParseFloat(rec[3], 64)
		lon, err2 := strconv.ParseFloat(rec[4], 64)
		alt, err3 := strconv.Atoi(rec[5])
		if err1 != nil || err2 != nil || err3 != nil {
			return nil, fmt.Errorf("comuni: %v: bad number", rec)
		}
		cm := &Comune{ISTAT: rec[0], Name: rec[1], Province: rec[2], Lat: lat, Lon: lon, AltitudeM: alt}
		key := Fold(cm.Name)
		c.byName[key] = append(c.byName[key], cm)
		c.all = append(c.all, cm)
	}
	return c, nil
}

// Len returns the number of comuni.
func (c *Comuni) Len() int { return len(c.all) }

// Lookup finds a comune by name, preferring province when names clash.  It
// returns nil when nothing matches.
func (c *Comuni) Lookup(name, province string) *Comune {
	cands := c.byName[Fold(name)]
	if len(cands) == 0 {
		// "Bologna (BO)", "Imola - Zona Pedagna": try the part before
		// the first separator.
		if i := strings.IndexAny(name, "(-/"); i > 0 {
			cands = c.byName[Fold(name[:i])]
		}
	}
	for _, cm := range cands {
		if province == "" || cm.Province == province {
			return cm
		}
	}
	if len(cands) > 0 {
		return cands[0]
	}
	return nil
}

var folder = transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)

// Fold normalizes a place name for comparison: lower case, no accents,
// punctuation as spaces, collapsed spaces.
func Fold(s string) string {
	t, _, err := transform.String(folder, s)
	if err != nil {
		t = s
	}
	t = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return ' '
	}, t)
	return strings.Join(strings.Fields(t), " ")
}

// DistanceKm returns the great-circle distance between two points.
func DistanceKm(lat1, lon1, lat2, lon2 float64) float64 {
	const r = 6371.0
	rad := math.Pi / 180
	dlat := (lat2 - lat1) * rad
	dlon := (lon2 - lon1) * rad
	a := math.Sin(dlat/2)*math.Sin(dlat/2) +
		math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Sin(dlon/2)*math.Sin(dlon/2)
	return 2 * r * math.Asin(math.Sqrt(a))
}
