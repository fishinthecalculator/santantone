// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

package config

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDefaults(t *testing.T) {
	cfg, err := Load([]string{"--state-dir", t.TempDir()}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:8080" || time.Duration(cfg.Interval) != 6*time.Hour ||
		time.Duration(cfg.MinRequestInterval) != 45*time.Second || cfg.MaxPagesPerRun != 10 ||
		len(cfg.Sources) != 3 || *cfg.MaxChecksPerRun != 5 {
		t.Errorf("defaults %+v", cfg)
	}
}

func TestFileThenFlags(t *testing.T) {
	file := filepath.Join(t.TempDir(), "c.json")
	os.WriteFile(file, []byte(`{
  "interval": "12h",
  "max_pages_per_run": 3,
  "sources": ["casa"],
  "searches": [{"province": "MO", "price_max": 1200, "surface_min": 60}]
}`), 0o644)
	cfg, err := Load([]string{"--config", file, "--max-pages-per-run", "5", "--state-dir", "/x"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if time.Duration(cfg.Interval) != 12*time.Hour || cfg.MaxPagesPerRun != 5 || len(cfg.Sources) != 1 ||
		cfg.Searches[0].Province != "MO" || *cfg.Searches[0].PriceMax != 1200 || cfg.StateDir != "/x" {
		t.Errorf("config %+v", cfg)
	}
}

func TestInvalid(t *testing.T) {
	dir := t.TempDir()
	write := func(s string) string {
		f := filepath.Join(dir, "c.json")
		os.WriteFile(f, []byte(s), 0o644)
		return f
	}
	for _, args := range [][]string{
		{"--sources", "ebay"},
		{"--interval", "1s"},
		{"--max-pages-per-run", "0"},
		{"--max-checks-per-run", "-1"},
		{"--config", write(`{"searches":[{"province":"RM"}]}`)},
		{"--config", write(`{"searches":[{"province":"BO"},{"province":"BO"}]}`)},
		{"--config", write(`{"searches":[{"province":"BO","price_min":900,"price_max":500}]}`)},
		{"--config", write(`{"unknown": 1}`)},
		{"stray"},
	} {
		if _, err := Load(append(args, "--state-dir", dir), io.Discard); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
}

func TestChecksCanBeDisabled(t *testing.T) {
	file := filepath.Join(t.TempDir(), "c.json")
	os.WriteFile(file, []byte(`{"max_checks_per_run": 0}`), 0o644)
	cfg, err := Load([]string{"--config", file, "--state-dir", "/x"}, io.Discard)
	if err != nil || *cfg.MaxChecksPerRun != 0 {
		t.Errorf("max_checks_per_run 0: %v, %v", cfg.MaxChecksPerRun, err)
	}
}
