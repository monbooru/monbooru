// Command textapp serves the text app's pages over a folder of text files,
// for a browser to drive: textapp -dir DATA -texts FOLDER -addr HOST:PORT.
package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"path/filepath"

	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/textapp/pages"
)

func main() {
	dir := flag.String("dir", "", "folder of the settings and the gallery's data")
	texts := flag.String("texts", "", "folder of the text files")
	addr := flag.String("addr", "127.0.0.1:18090", "address to listen on")
	flag.Parse()
	path := filepath.Join(*dir, "textapp.toml")
	cfg, err := pages.Open(filepath.Join(*dir, "data"), *texts, path)
	if err != nil {
		log.Fatal(err)
	}
	conf := pages.Loader.Provider(cfg)
	conf.Persist(path, "")
	s, err := pages.New(conf, path, jobs.NewManager())
	if err != nil {
		log.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Set.Active().Sync(context.Background(), 0, files.Naming{}, func(int, int, string) {}, func() {}); err != nil {
		log.Fatal(err)
	}
	log.Fatal(http.ListenAndServe(*addr, s.Handler()))
}
