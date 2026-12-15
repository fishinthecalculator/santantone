;;; SPDX-FileCopyrightText: 2026 Giacomo Leidi
;;; SPDX-License-Identifier: AGPL-3.0-or-later

;;; Development tools, on top of 'guix shell -D -f guix.scm'.
(specifications->manifest
 '("go@1.27" "gopls" "reuse" "make" "curl" "git"))
