// Package tag compares the names found in music files' tags, which are rarely
// spelled the same way twice.
package tag

import (
	"regexp"
	"strings"
	"unicode"
)

// Simplify reduces "The B-52's" and "B52s" to the same text.
func Simplify(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	letters := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, strings.TrimPrefix(name, "the "))
	if letters == "" {
		return name // such as the band "!!!"
	}
	return letters
}

var guests = regexp.MustCompile(`(?i)[\s(\[]+(feat|ft|featuring)[.\s].*`)

// MainArtist removes guests from an artist tag.
func MainArtist(artist string) string { return guests.ReplaceAllString(artist, "") }
