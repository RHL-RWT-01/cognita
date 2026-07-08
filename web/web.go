// Package web holds the embedded browser test console served at GET /.
// It is a development convenience, not part of the engine: the REST API
// remains the only real interface.
package web

import _ "embed"

// Index is the single-file test console (self-contained HTML/CSS/JS).
//
//go:embed index.html
var Index []byte

// Logo is the Cognita logo, served at GET /logo.png and used as the
// console favicon and header mark.
//
//go:embed logo.png
var Logo []byte
