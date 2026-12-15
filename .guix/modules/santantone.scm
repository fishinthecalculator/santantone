;;; SPDX-FileCopyrightText: 2026 Giacomo Leidi
;;; SPDX-License-Identifier: AGPL-3.0-or-later

(define-module (santantone)
  #:use-module (gnu packages bash)
  #:use-module (gnu packages chromium)
  #:use-module (gnu packages golang)
  #:use-module (gnu packages golang-build)
  #:use-module (gnu packages golang-web)
  #:use-module (gnu packages golang-xyz)
  #:use-module (guix build-system copy)
  #:use-module (guix build-system go)
  #:use-module (guix download)
  #:use-module (guix gexp)
  #:use-module (guix git-download)
  #:use-module ((guix licenses) #:prefix license:)
  #:use-module (guix packages)
  #:use-module (guix utils))

(define %source-dir
  (dirname (dirname (current-source-directory))))

;; From https://guix.gnu.org/en/blog/2023/from-development-environments-to-continuous-integrationthe-ultimate-guide-to-software-development-with-guix/
(define vcs-file?
  ;; Return true if the given file is under version control.
  (or (git-predicate %source-dir)
      (const #t)))                                ;not in a Git checkout

(define-public js-maplibre-gl
  (package
    (name "js-maplibre-gl")
    (version "6.22.0")
    (source
     ;; XXX: This is the npm tarball, which holds the prebuilt dist/.  The
     ;; upstream build needs a large node toolchain (rollup and many more)
     ;; that Guix lacks.  Fine for a personal channel, not for Guix proper.
     (origin
       (method url-fetch)
       (uri (string-append "https://registry.npmjs.org/maplibre-gl/-/maplibre-gl-"
                           version ".tgz"))
       (sha256
        (base32 "13qq3d77pyf68z84iqs84jvx73nni2bmg515p0gs3pyqg8lghmsn"))))
    (build-system copy-build-system)
    (arguments
     (list
      ;; Since version 6, MapLibre ships only ES modules: the main module
      ;; loads its worker from the same directory.
      #:install-plan
      #~'(("dist/maplibre-gl.mjs" "share/javascript/maplibre-gl/")
          ("dist/maplibre-gl-worker.mjs" "share/javascript/maplibre-gl/")
          ("dist/maplibre-gl.css" "share/javascript/maplibre-gl/")
          ("LICENSE.txt" "share/doc/js-maplibre-gl/"))))
    (home-page "https://maplibre.org/")
    (synopsis "Interactive vector tile maps in the browser")
    (description
     "MapLibre GL JS is a JavaScript library that renders interactive maps
from vector tiles and MapLibre styles with WebGL.")
    (license license:bsd-3)))

(define-public santantone
  (package
    (name "santantone")
    (version "0.1.0")
    (source
     (local-file "../.." "santantone-checkout"
                 #:recursive? #t
                 #:select? vcs-file?))
    (build-system go-build-system)
    (arguments
     (list
      #:go go-1.27
      #:import-path "santantone/cmd/santantone"
      #:unpack-path "santantone"
      #:install-source? #f
      #:build-flags
      #~(list (string-append "-ldflags=-s -w -X main.Version=" #$version))
      #:phases
      #~(modify-phases %standard-phases
          (add-after 'unpack 'vendor-maplibre
            ;; web/vendor is embedded into the binary.
            (lambda* (#:key inputs unpack-path #:allow-other-keys)
              (let ((maplibre (search-input-directory
                               inputs "share/javascript/maplibre-gl"))
                    (vendor (string-append "src/" unpack-path "/web/vendor")))
                (for-each (lambda (file)
                            (let ((target (string-append vendor "/" file)))
                              ;; Outside a Git checkout (or before the
                              ;; first commit) the source may hold a
                              ;; read-only copy from "make vendor".
                              (when (file-exists? target)
                                (delete-file target))
                              (copy-file (string-append maplibre "/" file)
                                         target)))
                          '("maplibre-gl.mjs" "maplibre-gl-worker.mjs"
                            "maplibre-gl.css")))))
          (replace 'check
            ;; The tests are offline: parsers run on recorded pages.
            (lambda* (#:key tests? unpack-path #:allow-other-keys)
              (when tests?
                (invoke "go" "vet" (string-append unpack-path "/..."))
                (invoke "go" "test" (string-append unpack-path "/...")))))
          (add-after 'install 'wrap
            (lambda* (#:key inputs #:allow-other-keys)
              (wrap-program (string-append #$output "/bin/santantone")
                `("SANTANTONE_CHROMIUM" =
                  (,(search-input-file inputs "bin/chromium")))))))))
    (native-inputs
     (list go-github-com-go-rod-rod
           go-golang-org-x-net
           go-golang-org-x-text
           go-modernc-org-sqlite
           js-maplibre-gl))
    (inputs
     (list bash-minimal ungoogled-chromium))
    (home-page "https://github.com/fishinthecalculator/santantone")
    (synopsis "Map of rental adverts around Bologna and Modena")
    (description
     "santantone periodically fetches rental adverts in the provinces of
Bologna and Modena from immobiliare.it, idealista.it and casa.it with a
headless Chromium, normalizes them, and shows them on a map in a web UI where
they can be filtered by price, surface, rooms and altitude of the comune.")
    (license license:agpl3+)))

santantone
