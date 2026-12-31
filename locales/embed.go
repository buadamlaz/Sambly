// Package locales embeds Sambly's translation resources. Keeping the
// embed directive here (rather than in internal/i18n) lets the
// locales/<lang>/<namespace>.json layout live at the repository root,
// where translators and docs/I18N.md expect to find it.
package locales

import "embed"

// Every directory here is a language Sambly offers.
//
//go:embed */*.json
var FS embed.FS
