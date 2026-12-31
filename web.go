// Package sambly holds what is built into the program, so that it is one file.
package sambly

import "embed"

// Web is the built web interface. "all:" because Vite may name an asset with a
// leading underscore.
//
//go:embed all:web
var Web embed.FS

// The terms of Sambly and of the projects built into it, which have to come
// with every copy of the program: sambly --licenses prints them.
//
//go:embed LICENSE
var License string

//go:embed THIRD_PARTY_NOTICES.md
var ThirdPartyNotices string
