package item

import (
	"strings"
	"sync"
)

var SupportedMIMETypes = sync.OnceValue(func() string {
	var tokens []string
	for _, ft := range RegisteredFileTypes() {
		tokens = append(append(tokens, ft.MIME), ft.Accept...)
	}
	return strings.Join(tokens, ",")
})

// Only for files the app names itself; a file added by hand keeps its name.
func ExtForFileType(fileType string) string {
	ft, ok := LookupFileType(fileType)
	if !ok {
		return ""
	}
	return ft.Exts[0]
}

// MIMEForFileType exists because http.ServeFile goes by the extension,
// which the bytes can contradict.
func MIMEForFileType(fileType string) string {
	ft, _ := LookupFileType(fileType)
	return ft.MIME
}
