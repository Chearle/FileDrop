package webui

import "embed"

// Files contains the embedded browser client.
//
//go:embed *.html *.js *.css favicon.ico vendor/*
var Files embed.FS
