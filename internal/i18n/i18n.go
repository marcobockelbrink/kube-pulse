// Package i18n provides localized, user-facing messages.
// One file per language lives in messages/ (en.json, de.json).
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
)

//go:embed messages/*.json
var messagesFS embed.FS

// DefaultLang is used when no language is configured.
const DefaultLang = "en"

// catalogPath returns the embedded message file of a language.
func catalogPath(lang string) string { return "messages/" + lang + ".json" }

// Translator resolves message keys for one language, falling back to English.
type Translator struct {
	lang     string
	messages map[string]string
}

// New loads the message catalog for lang. Unknown languages fall back to en.
func New(lang string) (*Translator, error) {
	if lang == "" {
		lang = DefaultLang
	}
	data, err := messagesFS.ReadFile(catalogPath(lang))
	if err != nil {
		if lang == DefaultLang {
			return nil, fmt.Errorf("load messages for %q: %w", lang, err)
		}
		data, err = messagesFS.ReadFile(catalogPath(DefaultLang))
		if err != nil {
			return nil, fmt.Errorf("load fallback messages: %w", err)
		}
	}
	msgs := map[string]string{}
	if err := json.Unmarshal(data, &msgs); err != nil {
		return nil, fmt.Errorf("parse messages for %q: %w", lang, err)
	}
	return &Translator{lang: lang, messages: msgs}, nil
}

// Lang returns the active language code.
func (t *Translator) Lang() string { return t.lang }

// T returns the message for key in the active language. If the key is missing
// in the active language, the English message is used; if that is missing too,
// the key itself is returned.
func (t *Translator) T(key string) string {
	if msg, ok := t.messages[key]; ok {
		return msg
	}
	if t.lang != DefaultLang {
		if data, err := messagesFS.ReadFile(catalogPath(DefaultLang)); err == nil {
			fallback := map[string]string{}
			if json.Unmarshal(data, &fallback) == nil {
				if msg, ok := fallback[key]; ok {
					return msg
				}
			}
		}
	}
	return key
}
