// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

package sources

import (
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"santantone/internal/fetch"
	"santantone/internal/model"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name+".html.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// checkListings asserts the invariants every parsed listing must hold.
func checkListings(t *testing.T, source string, items []model.Listing, wantCoords bool) {
	t.Helper()
	if len(items) < 10 {
		t.Fatalf("got %d listings, want at least 10", len(items))
	}
	seen := map[string]bool{}
	withSurface, withRooms, withCoords, withComune := 0, 0, 0, 0
	for _, l := range items {
		if l.Source != source {
			t.Errorf("%s: source %q", l.SourceID, l.Source)
		}
		if l.SourceID == "" || seen[l.SourceID] {
			t.Errorf("empty or duplicate id %q", l.SourceID)
		}
		seen[l.SourceID] = true
		if !strings.HasPrefix(l.URL, "https://") || !strings.Contains(l.URL, l.SourceID) {
			t.Errorf("%s: bad URL %q", l.SourceID, l.URL)
		}
		if l.PriceEUR < 50 || l.PriceEUR > 100000 {
			t.Errorf("%s: implausible price %d", l.SourceID, l.PriceEUR)
		}
		if l.Title == "" {
			t.Errorf("%s: no title", l.SourceID)
		}
		if l.SurfaceM2 != nil {
			withSurface++
			if *l.SurfaceM2 < 5 || *l.SurfaceM2 > 5000 {
				t.Errorf("%s: implausible surface %d", l.SourceID, *l.SurfaceM2)
			}
		}
		if l.Rooms != nil {
			withRooms++
		}
		if l.Comune != "" {
			withComune++
		}
		if l.Lat != nil && l.Lon != nil {
			withCoords++
			if *l.Lat < 43.5 || *l.Lat > 45.5 || *l.Lon < 10 || *l.Lon > 12.5 {
				t.Errorf("%s: coordinates %f,%f outside Emilia", l.SourceID, *l.Lat, *l.Lon)
			}
		}
	}
	n := len(items)
	if withSurface < n/2 || withRooms < n/2 || withComune < n*9/10 {
		t.Errorf("too few fields: surface %d, rooms %d, comune %d of %d", withSurface, withRooms, withComune, n)
	}
	if wantCoords && withCoords < n/2 {
		t.Errorf("only %d of %d listings have coordinates", withCoords, n)
	}
	t.Logf("%d listings; first: %+v", n, items[0])
}

func TestImmobiliareParse(t *testing.T) {
	items, pages, err := Immobiliare{}.Parse(fixture(t, "immobiliare"))
	if err != nil {
		t.Fatal(err)
	}
	if pages < 2 {
		t.Errorf("total pages %d, want more than 1", pages)
	}
	checkListings(t, "immobiliare", items, true)
}

func TestIdealistaParse(t *testing.T) {
	items, pages, err := Idealista{}.Parse(fixture(t, "idealista"))
	if err != nil {
		t.Fatal(err)
	}
	if pages < 2 {
		t.Errorf("total pages %d, want more than 1", pages)
	}
	checkListings(t, "idealista", items, false)
}

func TestCasaParse(t *testing.T) {
	items, pages, err := Casa{}.Parse(fixture(t, "casa"))
	if err != nil {
		t.Fatal(err)
	}
	if pages < 2 {
		t.Errorf("total pages %d, want more than 1", pages)
	}
	checkListings(t, "casa", items, true)
}

func TestFixturesAreNotBlockPages(t *testing.T) {
	for _, name := range []string{"immobiliare", "idealista", "casa"} {
		if fetch.IsBlockPage(fixture(t, name)) {
			t.Errorf("%s fixture is an anti-bot page: recapture it", name)
		}
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	page := []byte("<html><body><p>nothing here</p></body></html>")
	for _, s := range Registry {
		if _, _, err := s.Parse(page); err == nil {
			t.Errorf("%s: no error on a page without data", s.Name())
		}
	}
}

func TestPageURL(t *testing.T) {
	spec := model.SearchSpec{
		Province:   "MO",
		PriceMax:   model.Ptr(1200),
		SurfaceMin: model.Ptr(60),
		RoomsMin:   model.Ptr(2),
	}
	tests := []struct {
		src  model.Source
		page int
		want string
	}{
		{Immobiliare{}, 1, "https://www.immobiliare.it/affitto-case/modena-provincia/?criterio=dataModifica&localiMinimo=2&ordine=desc&prezzoMassimo=1200&superficieMinima=60"},
		{Immobiliare{}, 3, "https://www.immobiliare.it/affitto-case/modena-provincia/?criterio=dataModifica&localiMinimo=2&ordine=desc&pag=3&prezzoMassimo=1200&superficieMinima=60"},
		{Idealista{}, 1, "https://www.idealista.it/affitto-case/modena-provincia/con-prezzo_1200,dimensione_60,bilocali-2,trilocali-3,quadrilocali-4,5-locali-o-piu/?ordine=pubblicazione-desc"},
		{Idealista{}, 2, "https://www.idealista.it/affitto-case/modena-provincia/con-prezzo_1200,dimensione_60,bilocali-2,trilocali-3,quadrilocali-4,5-locali-o-piu/lista-2.htm?ordine=pubblicazione-desc"},
		{Casa{}, 1, "https://www.casa.it/srp/?tr=affitto&propertyTypeGroup=casa&q=c1c1a863&price=-1200&mq=60-&rooms=2-&sortType=date-desc"},
		{Casa{}, 4, "https://www.casa.it/srp/?tr=affitto&propertyTypeGroup=casa&q=c1c1a863&price=-1200&mq=60-&rooms=2-&sortType=date-desc&page=4"},
	}
	for _, tt := range tests {
		got, err := tt.src.PageURL(spec, tt.page)
		if err != nil {
			t.Fatal(err)
		}
		if got != tt.want {
			t.Errorf("%s page %d:\n got %s\nwant %s", tt.src.Name(), tt.page, got, tt.want)
		}
	}
	for _, s := range Registry {
		if _, err := s.PageURL(model.SearchSpec{Province: "RM"}, 1); err == nil {
			t.Errorf("%s: no error for an unsupported province", s.Name())
		}
	}
	if u, _ := (Idealista{}).PageURL(model.SearchSpec{Province: "BO"}, 1); u != "https://www.idealista.it/affitto-case/bologna-provincia/?ordine=pubblicazione-desc" {
		t.Errorf("idealista without filters: %s", u)
	}
}

func TestNormalizeFloor(t *testing.T) {
	tests := map[string]string{
		"T": "T", "R": "R", "S": "S", "S1": "S", "3": "3", "10": "10",
		"piano terra": "T", "Piano terra con ascensore": "T", "rialzato": "R",
		"seminterrato": "S", "2º piano con ascensore": "2", "2° piano": "2",
		"ultimo piano": "", "": "",
	}
	for in, want := range tests {
		got := NormalizeFloor(in)
		if (got == nil) != (want == "") || (got != nil && *got != want) {
			t.Errorf("NormalizeFloor(%q) = %v, want %q", in, got, want)
		}
	}
}

func TestLeadingInt(t *testing.T) {
	tests := map[string]int{"105 m²": 105, "1.000": 1000, "€ 1.250/mese": 1250, "5+": 5, "4": 4}
	for in, want := range tests {
		if got, ok := leadingInt(in); !ok || got != want {
			t.Errorf("leadingInt(%q) = %d, %v; want %d", in, got, ok, want)
		}
	}
	if _, ok := leadingInt("su richiesta"); ok {
		t.Error("leadingInt accepted a string without digits")
	}
}

func TestSplitIdealistaTitle(t *testing.T) {
	tests := []struct{ title, street, comune string }{
		{"Trilocale in Via Molino, 1, Fiorano Modenese", "Via Molino, 1", "Fiorano Modenese"},
		{"Bilocale in via Galliera, Bologna", "via Galliera", "Bologna"},
		{"Monolocale in Sasso Marconi", "", "Sasso Marconi"},
	}
	for _, tt := range tests {
		s, c := splitIdealistaTitle(tt.title)
		if s != tt.street || c != tt.comune {
			t.Errorf("splitIdealistaTitle(%q) = %q, %q", tt.title, s, c)
		}
	}
}

func TestDecodeJSString(t *testing.T) {
	in := []byte(`"{\"a\":\"caf\u00e9 \x41 \'q\' \ud83d\ude00\"}" rest`)
	got, rest, err := decodeJSString(in)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"a":"café A 'q' 😀"}`; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if !bytes.Equal(rest, []byte(" rest")) {
		t.Errorf("rest %q", rest)
	}
}

func TestAdvertClosed(t *testing.T) {
	tests := []struct {
		name string
		src  model.ClosedChecker
		id   string
		page model.Page
		want bool
	}{
		// Recorded pages: an open advert, and one deactivated in 2016,
		// which idealista serves as 404 with a notice.
		{"idealista open", Idealista{}, "10857537",
			model.Page{URL: "https://www.idealista.it/immobile/10857537/", Status: 200, HTML: fixture(t, "idealista-advert")}, false},
		{"idealista closed", Idealista{}, "10000001",
			model.Page{URL: "https://www.idealista.it/immobile/10000001/", Status: 404, HTML: fixture(t, "idealista-closed")}, true},
		{"idealista closed notice without status", Idealista{}, "10000001",
			model.Page{URL: "https://www.idealista.it/immobile/10000001/", HTML: fixture(t, "idealista-closed")}, true},
		{"casa open", Casa{}, "55442605",
			model.Page{URL: "https://www.casa.it/immobili/55442605/", Status: 200, HTML: fixture(t, "casa-advert")}, false},
		{"gone", Casa{}, "1", model.Page{URL: "https://www.casa.it/immobili/1/", Status: 410}, true},
		{"redirected to the search", Immobiliare{}, "123",
			model.Page{URL: "https://www.immobiliare.it/affitto-case/bologna/", Status: 200}, true},
		// No conclusion from errors: try again later.
		{"forbidden", Immobiliare{}, "123", model.Page{URL: "https://www.immobiliare.it/annunci/123/", Status: 403}, false},
		{"server error", Casa{}, "1", model.Page{URL: "https://www.casa.it/immobili/1/", Status: 503}, false},
	}
	for _, tt := range tests {
		if got := tt.src.AdvertClosed(tt.id, tt.page); got != tt.want {
			t.Errorf("%s: AdvertClosed = %v, want %v", tt.name, got, tt.want)
		}
	}
	for _, s := range Registry {
		if _, ok := s.(model.ClosedChecker); !ok {
			t.Errorf("%s does not implement ClosedChecker", s.Name())
		}
	}
}
