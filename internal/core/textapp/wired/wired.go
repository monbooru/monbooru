// Package wired wires the text app as a test binary starts.
package wired

import "github.com/monbooru/monbooru/internal/core/textapp"

func init() { textapp.Wire() }
