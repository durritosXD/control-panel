package web

import "embed"

//go:embed templates/*.html static/*
var EmbeddedFS embed.FS
