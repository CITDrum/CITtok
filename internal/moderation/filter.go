// Package moderation holds the word filter used on titles, captions and nicknames.
package moderation

import (
	"strings"
	"unicode"
)

// defaultWords is a short built-in list of words that are never allowed.
// Add more with blocked_words in cittok.toml.
var defaultWords = []string{
	"fuck", "fucking", "fucker", "shit", "bitch", "bastard", "asshole", "dick",
	"cunt", "slut", "whore", "nigger", "nigga", "faggot", "fag", "retard", "porn",
}

// Filter matches whole words, ignoring case and simple character swaps.
type Filter struct {
	words map[string]bool
}

// NewFilter builds a filter from the defaults plus extra words.
func NewFilter(extra []string) *Filter {
	f := &Filter{words: map[string]bool{}}
	for _, w := range append(append([]string{}, defaultWords...), extra...) {
		if w = normalize(w); w != "" {
			f.words[w] = true
		}
	}
	return f
}

// Blocked returns the first blocked word found in any of the texts, or "".
func (f *Filter) Blocked(texts ...string) string {
	for _, t := range texts {
		for _, word := range strings.FieldsFunc(normalize(t), func(r rune) bool { return !unicode.IsLetter(r) }) {
			if f.words[word] {
				return word
			}
		}
	}
	return ""
}

// normalize lower-cases and undoes common look-alike swaps (sh1t, $hit).
func normalize(s string) string {
	r := strings.NewReplacer("0", "o", "1", "i", "3", "e", "4", "a", "5", "s", "7", "t", "@", "a", "$", "s")
	return r.Replace(strings.ToLower(s))
}
