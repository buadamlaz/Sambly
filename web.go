// Package sambly holds the built web interface, so that the program is one
// file. "all:" because Vite may name an asset with a leading underscore.
package sambly

import "embed"

//go:embed all:web
var Web embed.FS
