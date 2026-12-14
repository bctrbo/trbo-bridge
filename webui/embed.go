// Package webui embeds the web page's static files (served by `trbo-bridge serve`).
// Plain HTML, JS and CSS: no build step, no CDN, no inline script (asl-web-ui's
// Content-Security-Policy applies: script-src 'self').
package webui

import "embed"

//go:embed index.html app.js style.css
var FS embed.FS
