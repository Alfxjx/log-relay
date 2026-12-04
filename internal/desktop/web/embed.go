package web

import "embed"

// FS embeds the standalone HTML/CSS/JS assets for the desktop and web UI.
//
//go:embed index.html styles.css app.js
var FS embed.FS
