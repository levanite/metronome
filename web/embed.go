package web

import "embed"

// FS holds the built-in UI assets served by the server, so the binary is
// self-contained.
//
//go:embed index.html app.js styles.css modal.css js fonts icons
var FS embed.FS
