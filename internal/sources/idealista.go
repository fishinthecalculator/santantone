// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

package sources

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"santantone/internal/model"
)

// Idealista reads the advert cards of idealista.it search pages.  The cards
// carry no coordinates: the scheduler geocodes them.
type Idealista struct{}

const (
	idealistaBase    = "https://www.idealista.it"
	idealistaPerPage = 30
)

var idealistaProvinces = map[string]string{
	"BO": "bologna-provincia",
	"MO": "modena-provincia",
}

// idealistaRooms are the room filter segments, indexed by room count; the
// last one means "5 or more".
var idealistaRooms = []string{"", "monolocali-1", "bilocali-2", "trilocali-3", "quadrilocali-4", "5-locali-o-piu"}

func (Idealista) Name() string { return "idealista" }

func (Idealista) PageURL(spec model.SearchSpec, page int) (string, error) {
	slug, ok := idealistaProvinces[spec.Province]
	if !ok {
		return "", fmt.Errorf("idealista: unsupported province %q", spec.Province)
	}
	var filters []string
	// XXX: "prezzo-min_" and "dimensione-max_" are unverified.
	if spec.PriceMin != nil {
		filters = append(filters, fmt.Sprintf("prezzo-min_%d", *spec.PriceMin))
	}
	if spec.PriceMax != nil {
		filters = append(filters, fmt.Sprintf("prezzo_%d", *spec.PriceMax))
	}
	if spec.SurfaceMin != nil {
		filters = append(filters, fmt.Sprintf("dimensione_%d", *spec.SurfaceMin))
	}
	if spec.SurfaceMax != nil {
		filters = append(filters, fmt.Sprintf("dimensione-max_%d", *spec.SurfaceMax))
	}
	if spec.RoomsMin != nil || spec.RoomsMax != nil {
		lo, hi := 1, len(idealistaRooms)-1
		if spec.RoomsMin != nil {
			lo = max(lo, *spec.RoomsMin)
		}
		if spec.RoomsMax != nil {
			hi = min(hi, *spec.RoomsMax)
		}
		if lo > hi {
			return "", fmt.Errorf("idealista: empty room range %d-%d", lo, hi)
		}
		filters = append(filters, idealistaRooms[lo:hi+1]...)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%s/affitto-case/%s/", idealistaBase, slug)
	if len(filters) > 0 {
		fmt.Fprintf(&b, "con-%s/", strings.Join(filters, ","))
	}
	if page > 1 {
		fmt.Fprintf(&b, "lista-%d.htm", page)
	}
	b.WriteString("?ordine=pubblicazione-desc")
	return b.String(), nil
}

var (
	idealistaTotalRe = regexp.MustCompile(`listingTotalResults"?\s*:\s*"?(\d+)`)
	idealistaIDRe    = regexp.MustCompile(`/immobile/(\d+)`)
)

func (Idealista) Parse(page []byte) ([]model.Listing, int, error) {
	doc, err := html.Parse(bytes.NewReader(page))
	if err != nil {
		return nil, 0, fmt.Errorf("idealista: %w", err)
	}
	var items []model.Listing
	cards := 0
	walk(doc, func(n *html.Node) bool {
		if n.Type == html.ElementNode && n.Data == "article" && hasClass(n, "item") && attr(n, "data-element-id") != "" {
			cards++
			if l, ok := idealistaCard(n); ok {
				items = append(items, l)
			}
			return false
		}
		return true
	})

	total := -1
	if m := idealistaTotalRe.FindSubmatch(page); m != nil {
		total, _ = strconv.Atoi(string(m[1]))
	}
	if total < 0 && cards == 0 {
		return nil, 0, fmt.Errorf("idealista: %w", errNoData)
	}
	pages := 1
	if total >= 0 {
		pages = (total + idealistaPerPage - 1) / idealistaPerPage
	}
	return items, pages, nil
}

func idealistaCard(card *html.Node) (model.Listing, bool) {
	l := model.Listing{Source: "idealista", SourceID: attr(card, "data-element-id")}
	var price string
	var details []string
	walk(card, func(n *html.Node) bool {
		if n.Type != html.ElementNode {
			return true
		}
		switch {
		case n.Data == "a" && hasClass(n, "item-link"):
			href := attr(n, "href")
			l.URL = absURL(idealistaBase, href)
			l.Title = strings.TrimSpace(attr(n, "title"))
			if l.Title == "" {
				l.Title = text(n)
			}
			if m := idealistaIDRe.FindStringSubmatch(href); m != nil {
				l.SourceID = m[1]
			}
		case hasClass(n, "item-price"):
			price = attr(n, "data-price")
			if price == "" {
				price = text(n)
			}
		case hasClass(n, "item-detail"):
			details = append(details, text(n))
		}
		return true
	})

	p, ok := leadingInt(price)
	if !ok || p <= 0 || l.SourceID == "" || l.URL == "" {
		return l, false // e.g. shared rooms with no price
	}
	l.PriceEUR = p
	for _, d := range details {
		ld := strings.ToLower(d)
		switch {
		case strings.Contains(ld, "m²") || strings.Contains(ld, "m2"):
			l.SurfaceM2 = leadingIntPtr(d)
		case strings.Contains(ld, "local"):
			l.Rooms = leadingIntPtr(d)
		case strings.Contains(ld, "piano") || strings.Contains(ld, "interrato"):
			l.FloorRaw = d
			l.Floor = NormalizeFloor(d)
		}
	}
	l.Address, l.Comune = splitIdealistaTitle(l.Title)
	return l, true
}

// splitIdealistaTitle splits "Trilocale in Via Molino, 1, Fiorano Modenese"
// into the street ("Via Molino, 1") and the comune ("Fiorano Modenese").
// A title with no comma, such as "Bilocale in Sasso Marconi", yields only a
// place name, returned as the comune.
func splitIdealistaTitle(title string) (street, comune string) {
	rest := title
	if i := strings.Index(rest, " in "); i >= 0 {
		rest = rest[i+len(" in "):]
	}
	parts := strings.Split(rest, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	if len(parts) == 1 {
		return "", parts[0]
	}
	return strings.Join(parts[:len(parts)-1], ", "), parts[len(parts)-1]
}

// walk calls f on n and its descendants in document order, descending into
// a node's children only while f returns true.
func walk(n *html.Node, f func(*html.Node) bool) {
	if !f(n) {
		return
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walk(c, f)
	}
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, class string) bool {
	for _, c := range strings.Fields(attr(n, "class")) {
		if c == class {
			return true
		}
	}
	return false
}

// text returns the white-space-collapsed text content of n.
func text(n *html.Node) string {
	var b strings.Builder
	walk(n, func(c *html.Node) bool {
		if c.Type == html.TextNode {
			b.WriteString(c.Data)
			b.WriteByte(' ')
		}
		return true
	})
	return strings.Join(strings.Fields(b.String()), " ")
}

// NewestFirst reports that results are sorted by publication date, newest
// first (ordine=pubblicazione-desc).
func (Idealista) NewestFirst() bool { return true }
