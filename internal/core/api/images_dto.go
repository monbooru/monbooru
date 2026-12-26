package api

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/monbooru/monwire/loader"
)

func ValidateMaxLen(field, s string, max int) error {
	if utf8.RuneCountInString(s) > max {
		return fmt.Errorf("%s must be %d characters or less", field, max)
	}
	return nil
}

func ValidateImageCollection(s string) error {
	return ValidateMaxLen("collection", s, loader.MaxCollection)
}

// validateCollectionName is for a name the caller picks; a push keeps a
// site's pool name as it came.
func ValidateCollectionName(s string) error {
	if strings.ContainsFunc(s, unicode.IsControl) {
		return fmt.Errorf("collection must not hold a control character")
	}
	return ValidateImageCollection(s)
}
