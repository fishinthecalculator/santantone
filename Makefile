# SPDX-FileCopyrightText: 2026 Giacomo Leidi
# SPDX-License-Identifier: AGPL-3.0-or-later

MAPLIBRE_VERSION = 6.22.0
MAPLIBRE_TGZ = maplibre-gl-$(MAPLIBRE_VERSION).tgz
MAPLIBRE_URL = https://registry.npmjs.org/maplibre-gl/-/$(MAPLIBRE_TGZ)
VENDOR = web/vendor/maplibre-gl.mjs web/vendor/maplibre-gl-worker.mjs web/vendor/maplibre-gl.css

GO ?= go
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS = -X main.Version=$(VERSION)

.PHONY: all build windows vendor test vet check clean

all: build

build: $(VENDOR)
	$(GO) build -ldflags '$(LDFLAGS)' -o santantone ./cmd/santantone

windows: $(VENDOR)
	GOOS=windows GOARCH=amd64 $(GO) build -ldflags '$(LDFLAGS)' -o santantone.exe ./cmd/santantone

vendor: $(VENDOR)

$(MAPLIBRE_TGZ):
	curl -fsSL -o $@ $(MAPLIBRE_URL)

$(VENDOR) &: $(MAPLIBRE_TGZ)
	tar -xzf $< -C web/vendor --strip-components=2 \
	    package/dist/maplibre-gl.mjs package/dist/maplibre-gl-worker.mjs \
	    package/dist/maplibre-gl.css
	touch $(VENDOR)

vet:
	$(GO) vet ./...

test:
	$(GO) test ./...

check: vet test

clean:
	rm -f santantone santantone.exe $(VENDOR) $(MAPLIBRE_TGZ)
