;;; SPDX-FileCopyrightText: 2026 Giacomo Leidi
;;; SPDX-License-Identifier: AGPL-3.0-or-later

(define-module (santantone-services)
  #:use-module (gnu home services)
  #:use-module (gnu home services shepherd)
  #:use-module (gnu packages admin)
  #:use-module (gnu packages guile)
  #:use-module (gnu services)
  #:use-module (gnu services configuration)
  #:use-module (gnu services shepherd)
  #:use-module (gnu system shadow)
  #:use-module (guix gexp)
  #:use-module (guix records)
  #:use-module (ice-9 match)
  #:use-module (srfi srfi-1)
  #:use-module (santantone)
  #:export (santantone-search
            santantone-search?
            santantone-search-province
            santantone-search-price-min
            santantone-search-price-max
            santantone-search-surface-min
            santantone-search-surface-max
            santantone-search-rooms-min
            santantone-search-rooms-max

            santantone-configuration
            santantone-configuration?
            santantone-configuration-package
            santantone-configuration-listen
            santantone-configuration-interval
            santantone-configuration-min-request-interval
            santantone-configuration-max-pages-per-run
            santantone-configuration-max-checks-per-run
            santantone-configuration-sources
            santantone-configuration-searches
            santantone-configuration-state-directory
            santantone-configuration-log-file
            santantone-configuration-chromium-no-sandbox?
            santantone-configuration-extra-arguments

            santantone-config-file
            santantone-shepherd-service
            santantone-service-type
            home-santantone-service-type))

;;; Commentary:
;;;
;;; Guix System and Guix Home services for santantone.  Both share one
;;; configuration record and 'santantone-shepherd-service'; they differ only
;;; in the account the daemon runs as and in default file names.
;;;
;;; Code:

(define (integer-or-false? x)
  (or (not x) (exact-integer? x)))

(define (string-or-false? x)
  (or (not x) (string? x)))

(define (province? x)
  (member x '("BO" "MO")))

(define-configuration/no-serialization santantone-search
  (province
   (province "BO")
   "The province to search: @code{\"BO\"} (Bologna) or @code{\"MO\"}
(Modena).  Each province may appear in one search only.")
  (price-min
   (integer-or-false #f)
   "Minimum monthly rent in euros, or @code{#f}.")
  (price-max
   (integer-or-false #f)
   "Maximum monthly rent in euros, or @code{#f}.")
  (surface-min
   (integer-or-false #f)
   "Minimum surface in square metres, or @code{#f}.")
  (surface-max
   (integer-or-false #f)
   "Maximum surface in square metres, or @code{#f}.")
  (rooms-min
   (integer-or-false #f)
   "Minimum number of rooms, or @code{#f}.")
  (rooms-max
   (integer-or-false #f)
   "Maximum number of rooms, or @code{#f}."))

(define (list-of-santantone-searches? lst)
  (and (list? lst) (every santantone-search? lst)))

(define-configuration/no-serialization santantone-configuration
  (package
   (file-like santantone)
   "The santantone package.")
  (listen
   (string "127.0.0.1:8080")
   "The address the web UI listens on.  There is no authentication: keep
it on the loopback interface.")
  (interval
   (string "6h")
   "Time between two fetch runs, as a Go duration.")
  (min-request-interval
   (string "45s")
   "Minimum gap between two page loads (plus 0–50% jitter).  Keep it slow:
the platforms block clients that hurry.")
  (max-pages-per-run
   (integer 10)
   "Maximum pages per platform and search in one run.")
  (max-checks-per-run
   (integer 5)
   "How many adverts per platform and run are opened to find closed ones,
among those the run did not meet.  Closed adverts are deleted.  0 disables
the checks.")
  (sources
   (list-of-strings '("immobiliare" "idealista" "casa"))
   "The platforms to fetch.")
  (searches
   (list-of-santantone-searches (list (santantone-search)))
   "The searches, as @code{santantone-search} records.  Keep them broad:
the web UI filters locally.")
  (state-directory
   (string-or-false #f)
   "Directory for the database and the browser profile.  @code{#f} means
@file{/var/lib/santantone} for the system service and
@file{$XDG_STATE_HOME/santantone} for the Home service.")
  (log-file
   (string-or-false #f)
   "Log file.  @code{#f} means @file{/var/log/santantone.log} for the
system service and @file{$XDG_STATE_HOME/log/santantone.log} for the Home
service.")
  (chromium-no-sandbox?
   (boolean #f)
   "Whether to disable the Chromium sandbox, for systems without
unprivileged user namespaces.")
  (extra-arguments
   (list-of-strings '())
   "Extra command-line arguments for @command{santantone}."))


;;;
;;; Shared helpers.
;;;

(define (search->scm search)
  ;; The JSON object of SEARCH, as an alist for guile-json; unset bounds
  ;; are left out.
  (match-record search <santantone-search>
    (province price-min price-max surface-min surface-max rooms-min rooms-max)
    (cons (cons "province" province)
          (filter-map (match-lambda
                        ((key . value) (and value (cons key value))))
                      `(("price_min" . ,price-min)
                        ("price_max" . ,price-max)
                        ("surface_min" . ,surface-min)
                        ("surface_max" . ,surface-max)
                        ("rooms_min" . ,rooms-min)
                        ("rooms_max" . ,rooms-max))))))

(define (santantone-config-file config)
  "Return the JSON configuration file for CONFIG: the sources and
searches.  Everything else goes on the command line."
  (match-record config <santantone-configuration> (sources searches)
    (let ((json `(("sources" . ,(list->vector sources))
                  ("searches" . ,(list->vector (map search->scm searches))))))
      (computed-file "santantone.json"
                     (with-extensions (list guile-json-4)
                       #~(begin
                           (use-modules (json))
                           (call-with-output-file #$output
                             (lambda (port)
                               (scm->json '#$json port #:pretty #t)))))))))

(define* (santantone-shepherd-service config
                                      #:key user group state-directory
                                      log-file (requirement '()))
  "Return the Shepherd service running santantone with CONFIG.  USER and
GROUP, when true, are the account to run as.  STATE-DIRECTORY, when true,
is passed as '--state-dir'.  LOG-FILE is a string or a gexp."
  (match-record config <santantone-configuration>
    (package listen interval min-request-interval max-pages-per-run
     max-checks-per-run chromium-no-sandbox? extra-arguments)
    (list
     (shepherd-service
      (provision '(santantone))
      (documentation "Fetch rental adverts and serve them on a map.")
      (requirement requirement)
      (start
       #~(make-forkexec-constructor
          (list #$(file-append package "/bin/santantone")
                "--config" #$(santantone-config-file config)
                "--listen" #$listen
                "--interval" #$interval
                "--min-request-interval" #$min-request-interval
                "--max-pages-per-run" #$(number->string max-pages-per-run)
                "--max-checks-per-run" #$(number->string max-checks-per-run)
                #$@(if state-directory
                       (list "--state-dir" state-directory)
                       '())
                #$@(if chromium-no-sandbox?
                       '("--chromium-no-sandbox")
                       '())
                #$@extra-arguments)
          #$@(if user
                 (list #:user user #:group group)
                 '())
          #:log-file #$log-file
          #:environment-variables
          (append #$(if user
                        #~(list (string-append "HOME="
                                               (passwd:dir (getpwnam #$user))))
                        #~'())
                  (default-environment-variables))))
      (stop #~(make-kill-destructor))))))


;;;
;;; Guix System.
;;;

(define %santantone-user "santantone")

(define (system-state-directory config)
  (or (santantone-configuration-state-directory config)
      "/var/lib/santantone"))

(define (santantone-accounts config)
  (list (user-group
         (name %santantone-user)
         (system? #t))
        (user-account
         (name %santantone-user)
         (group %santantone-user)
         (system? #t)
         (comment "santantone daemon")
         ;; Chromium writes its caches under HOME.
         (home-directory (system-state-directory config))
         (create-home-directory? #f)
         (shell (file-append shadow "/sbin/nologin")))))

(define (santantone-activation config)
  (let ((directory (system-state-directory config)))
    (with-imported-modules '((guix build utils))
      #~(begin
          (use-modules (guix build utils))
          (let ((user (getpwnam #$%santantone-user)))
            (mkdir-p #$directory)
            (chown #$directory (passwd:uid user) (passwd:gid user))
            (chmod #$directory #o700))))))

(define (santantone-system-shepherd-service config)
  (santantone-shepherd-service
   config
   #:user %santantone-user
   #:group %santantone-user
   #:state-directory (system-state-directory config)
   #:log-file (or (santantone-configuration-log-file config)
                  "/var/log/santantone.log")
   ;; Not 'networking': not every system provides it, and a run without
   ;; network just fails and is retried at the next interval.
   #:requirement '(user-processes loopback)))

(define santantone-service-type
  (service-type
   (name 'santantone)
   (extensions
    (list (service-extension account-service-type santantone-accounts)
          (service-extension activation-service-type santantone-activation)
          (service-extension shepherd-root-service-type
                             santantone-system-shepherd-service)))
   (default-value (santantone-configuration))
   (description "Run santantone, which fetches rental adverts around Bologna
and Modena and shows them on a map.")))


;;;
;;; Guix Home.
;;;

(define (santantone-home-shepherd-service config)
  (santantone-shepherd-service
   config
   ;; #f lets santantone pick $XDG_STATE_HOME/santantone.
   #:state-directory (santantone-configuration-state-directory config)
   #:log-file (or (santantone-configuration-log-file config)
                  #~(string-append
                     (or (getenv "XDG_STATE_HOME")
                         (string-append (getenv "HOME") "/.local/state"))
                     "/log/santantone.log"))))

(define home-santantone-service-type
  (service-type
   (name 'home-santantone)
   (extensions
    (list (service-extension home-shepherd-service-type
                             santantone-home-shepherd-service)))
   (default-value (santantone-configuration))
   (description "Run santantone as a user service, which fetches rental
adverts around Bologna and Modena and shows them on a map.")))
