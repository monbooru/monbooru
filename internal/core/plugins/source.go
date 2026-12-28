package plugins

import "strings"

const sourcePrefix = "plugin:"

// Source is the tag source a contract 2 plugin's tags go under.
func Source(name string) string { return sourcePrefix + name }

// OwnedSource is a tag source that belongs to a plugin or to an automation,
// which no other caller may name.
func OwnedSource(source string) bool {
	s := strings.ToLower(strings.TrimSpace(source))
	return strings.HasPrefix(s, sourcePrefix) || strings.HasPrefix(s, "automation:")
}
