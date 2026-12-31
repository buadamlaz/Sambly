// Package i18n loads Sambly's translation resources and resolves keys with
// a fallback to the default locale. It knows nothing about HTTP; callers
// decide which locale applies to a given request or user.
package i18n

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strings"
)

// Bundle holds every loaded translation, flattened to "namespace.key".
type Bundle struct {
	defaultLocale string
	strings       map[string]map[string]string // locale -> "namespace.key" -> value
}

// Load reads every language under fsys (as produced by locales.FS): one
// directory each, with a JSON file per namespace.
func Load(fsys fs.FS, defaultLocale string) (*Bundle, error) {
	b := &Bundle{defaultLocale: defaultLocale, strings: map[string]map[string]string{}}
	files, err := fs.Glob(fsys, "*/*.json")
	if err != nil {
		return nil, fmt.Errorf("i18n: %w", err)
	}
	for _, file := range files {
		data, err := fs.ReadFile(fsys, file)
		if err != nil {
			return nil, fmt.Errorf("i18n: reading %s: %w", file, err)
		}
		var kv map[string]string
		if err := json.Unmarshal(data, &kv); err != nil {
			return nil, fmt.Errorf("i18n: parsing %s: %w", file, err)
		}
		locale, name := path.Split(file)
		locale = strings.TrimSuffix(locale, "/")
		if b.strings[locale] == nil {
			b.strings[locale] = map[string]string{}
		}
		for k, v := range kv {
			b.strings[locale][strings.TrimSuffix(name, ".json")+"."+k] = v
		}
	}
	if !b.IsSupported(defaultLocale) {
		return nil, fmt.Errorf("i18n: there is no language %q", defaultLocale)
	}
	return b, nil
}

// IsSupported reports whether Sambly speaks locale.
func (b *Bundle) IsSupported(locale string) bool {
	return b.strings[locale] != nil
}

// DefaultLocale returns the fallback locale (always "en").
func (b *Bundle) DefaultLocale() string {
	return b.defaultLocale
}

// Resolve normalizes an arbitrary requested locale to one Sambly actually
// serves, falling back to the default locale.
func (b *Bundle) Resolve(requested string) string {
	if b.IsSupported(requested) {
		return requested
	}
	return b.defaultLocale
}

// All returns every translated string for locale (falling back per-key to
// the default locale), flattened as "namespace.key" -> value. Used to hand
// the ported static frontend a locale bundle it can render from client-side
// JavaScript without a server-rendered template.
func (b *Bundle) All(locale string) map[string]string {
	resolved := b.Resolve(locale)
	merged := make(map[string]string, len(b.strings[b.defaultLocale]))
	for k, v := range b.strings[b.defaultLocale] {
		// Plural forms are the language's own business: one it doesn't have
		// is not missing.
		if resolved == b.defaultLocale || !pluralForm.MatchString(k) {
			merged[k] = v
		}
	}
	for k, v := range b.strings[resolved] {
		merged[k] = v
	}
	return merged
}

var pluralForm = regexp.MustCompile(`_(zero|one|two|few|many)$`)

// T resolves "namespace.key" in locale, falling back to the default locale
// and finally to the key itself so a missing translation is visible rather
// than silently blank. args are applied as %-style Sprintf substitutions
// against named placeholders of the form {name} present in the string.
func (b *Bundle) T(locale, key string, args map[string]string) string {
	locale = b.Resolve(locale)
	value, ok := b.strings[locale][key]
	if !ok {
		value, ok = b.strings[b.defaultLocale][key]
	}
	if !ok {
		return key
	}
	for name, v := range args {
		value = strings.ReplaceAll(value, "{"+name+"}", v)
	}
	return value
}
