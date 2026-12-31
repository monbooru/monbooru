// Package wired wires monbooru as a test binary starts.
package wired

import "github.com/monbooru/monbooru/internal/wiring"

func init() { wiring.Monbooru() }
