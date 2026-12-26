package web

import (
	"bytes"
	"embed"
	"io/fs"
	"time"
)

//go:embed static templates
var FS embed.FS

// Patterns are the template files of FS in the order they parse:
// monbooru's own parts of the library's slots, in templates/slots, last.
var Patterns = []string{"templates/*.html", "templates/partials/*.html", "templates/slots/*.html"}

// Static is FS's static folder as served: the library's main.css and
// main.js come with monbooru's own monbooru.css and monbooru.js after
// them, each pair in the one file.
var Static fs.FS = stacked(map[string]string{"main.css": "monbooru.css", "main.js": "monbooru.js"})

type stack struct {
	fs.FS
	files map[string][]byte
}

func stacked(own map[string]string) fs.FS {
	static, err := fs.Sub(FS, "static")
	if err != nil {
		panic(err)
	}
	s := stack{static, map[string][]byte{}}
	for lib, app := range own {
		a, err := fs.ReadFile(static, lib)
		if err != nil {
			panic(err)
		}
		b, err := fs.ReadFile(static, app)
		if err != nil {
			panic(err)
		}
		s.files[lib] = append(a, b...)
	}
	return s
}

func (s stack) Open(name string) (fs.File, error) {
	if b, ok := s.files[name]; ok {
		return &stackFile{bytes.NewReader(b), name, int64(len(b))}, nil
	}
	return s.FS.Open(name)
}

type stackFile struct {
	*bytes.Reader
	name string
	size int64
}

func (f *stackFile) Stat() (fs.FileInfo, error) { return f, nil }
func (f *stackFile) Close() error               { return nil }
func (f *stackFile) Name() string               { return f.name }
func (f *stackFile) Size() int64                { return f.size }
func (f *stackFile) Mode() fs.FileMode          { return 0o444 }
func (f *stackFile) ModTime() time.Time         { return time.Time{} }
func (f *stackFile) IsDir() bool                { return false }
func (f *stackFile) Sys() any                   { return nil }
