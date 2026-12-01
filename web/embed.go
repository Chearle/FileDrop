package webui

import "embed"

// Files contains the embedded browser client.
//
//go:embed *.html *.js *.css favicon.ico
var Files embed.FS
