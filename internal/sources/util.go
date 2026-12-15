// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

package sources

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// flexString decodes a JSON string, number or boolean as a string, and
// null as "".  Platforms are inconsistent about these types.
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	switch {
	case bytes.Equal(b, []byte("null")):
		*f = ""
	case len(b) > 0 && b[0] == '"':
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = flexString(s)
	default:
		*f = flexString(b)
	}
	return nil
}

// flexFloat decodes a JSON number or numeric string; null and "" leave it
// unset.
type flexFloat struct {
	V     float64
	Valid bool
}

func (f *flexFloat) UnmarshalJSON(b []byte) error {
	var s flexString
	if err := s.UnmarshalJSON(b); err != nil {
		return err
	}
	if s == "" {
		*f = flexFloat{}
		return nil
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(string(s)), 64)
	if err != nil {
		return fmt.Errorf("not a number: %q", s)
	}
	*f = flexFloat{V: v, Valid: true}
	return nil
}

// Ptr returns a pointer to the value, or nil if it is unset or zero
// (platforms use 0 for "unknown" coordinates).
func (f flexFloat) Ptr() *float64 {
	if !f.Valid || f.V == 0 {
		return nil
	}
	v := f.V
	return &v
}

// leadingInt parses the first run of digits in s, skipping Italian
// thousands separators ("1.000 €" → 1000, "105 m²" → 105, "5+" → 5).
func leadingInt(s string) (int, bool) {
	var digits strings.Builder
	started := false
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			digits.WriteRune(r)
			started = true
		case started && r == '.':
			// Thousands separator.
		case started:
			goto done
		}
	}
done:
	if digits.Len() == 0 {
		return 0, false
	}
	n, err := strconv.Atoi(digits.String())
	if err != nil {
		return 0, false
	}
	return n, true
}

func leadingIntPtr(s string) *int {
	if n, ok := leadingInt(s); ok {
		return &n
	}
	return nil
}

// NormalizeFloor maps a floor description to "T" (terra), "R" (rialzato),
// "S" (seminterrato/interrato) or a floor number.  It returns nil when the
// floor is unknown or not comparable (e.g. "ultimo piano").
func NormalizeFloor(raw string) *string {
	s := strings.ToLower(strings.TrimSpace(raw))
	ret := func(v string) *string { return &v }
	switch {
	case s == "":
		return nil
	// "seminterrato" contains "terra": test it first.
	case strings.Contains(s, "interrato"),
		len(s) <= 2 && s[0] == 's' && (len(s) == 1 || unicode.IsDigit(rune(s[1]))):
		return ret("S")
	case s == "t" || strings.Contains(s, "terra"):
		return ret("T")
	case s == "r" || strings.Contains(s, "rialzato"):
		return ret("R")
	}
	if n, ok := leadingInt(s); ok {
		return ret(strconv.Itoa(n))
	}
	return nil
}

// absURL resolves ref against base.
func absURL(base, ref string) string {
	if ref == "" {
		return ""
	}
	b, err := url.Parse(base)
	if err != nil {
		return ref
	}
	r, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return b.ResolveReference(r).String()
}

// errNoData is returned when a page has none of the expected embedded data.
var errNoData = errors.New("expected data not found in page")

// scriptByID returns the text content of <script id="id">.
func scriptByID(page []byte, id string) ([]byte, error) {
	for _, q := range []string{`id="` + id + `"`, `id='` + id + `'`, `id=` + id + `>`} {
		i := bytes.Index(page, []byte(q))
		if i < 0 {
			continue
		}
		start := bytes.IndexByte(page[i:], '>')
		if start < 0 {
			break
		}
		start += i + 1
		end := bytes.Index(page[start:], []byte("</script>"))
		if end < 0 {
			break
		}
		return page[start : start+end], nil
	}
	return nil, fmt.Errorf("script #%s: %w", id, errNoData)
}

// decodeJSString decodes the JavaScript string literal at the start of s
// (delimited by ' or "), returning its value and the rest of s.
func decodeJSString(s []byte) (string, []byte, error) {
	if len(s) == 0 || (s[0] != '"' && s[0] != '\'') {
		return "", nil, errors.New("not a string literal")
	}
	quote := s[0]
	var out strings.Builder
	i := 1
	hex := func(h []byte) (rune, bool) {
		v, err := strconv.ParseUint(string(h), 16, 32)
		return rune(v), err == nil
	}
	for i < len(s) {
		c := s[i]
		switch {
		case c == quote:
			return out.String(), s[i+1:], nil
		case c == '\\':
			if i+1 >= len(s) {
				return "", nil, errors.New("unterminated escape")
			}
			e := s[i+1]
			i += 2
			switch e {
			case 'n':
				out.WriteByte('\n')
			case 't':
				out.WriteByte('\t')
			case 'r':
				out.WriteByte('\r')
			case 'b':
				out.WriteByte('\b')
			case 'f':
				out.WriteByte('\f')
			case 'v':
				out.WriteByte('\v')
			case '0':
				out.WriteByte(0)
			case '\n':
				// Line continuation.
			case 'x':
				if i+2 > len(s) {
					return "", nil, errors.New("bad \\x escape")
				}
				r, ok := hex(s[i : i+2])
				if !ok {
					return "", nil, errors.New("bad \\x escape")
				}
				out.WriteRune(r)
				i += 2
			case 'u':
				var r rune
				if i < len(s) && s[i] == '{' {
					end := bytes.IndexByte(s[i:], '}')
					if end < 0 {
						return "", nil, errors.New("bad \\u{} escape")
					}
					v, ok := hex(s[i+1 : i+end])
					if !ok {
						return "", nil, errors.New("bad \\u{} escape")
					}
					r = v
					i += end + 1
				} else {
					if i+4 > len(s) {
						return "", nil, errors.New("bad \\u escape")
					}
					v, ok := hex(s[i : i+4])
					if !ok {
						return "", nil, errors.New("bad \\u escape")
					}
					r = v
					i += 4
					// Surrogate pair.
					if utf16.IsSurrogate(r) && i+6 <= len(s) && s[i] == '\\' && s[i+1] == 'u' {
						if lo, ok := hex(s[i+2 : i+6]); ok {
							if dec := utf16.DecodeRune(r, lo); dec != utf8.RuneError {
								r = dec
								i += 6
							}
						}
					}
				}
				out.WriteRune(r)
			default:
				out.WriteByte(e)
			}
		default:
			out.WriteByte(c)
			i++
		}
	}
	return "", nil, errors.New("unterminated string literal")
}

// skipSpace returns s without leading ASCII white space.
func skipSpace(s []byte) []byte { return bytes.TrimLeft(s, " \t\r\n") }
