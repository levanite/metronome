package web

import "embed"

// FS holds the built-in UI assets served by the server, so the binary is
// self-contained.
//
//go:embed index.html app.js styles.css js
var FS embed.FS
