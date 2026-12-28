package tagger

import "github.com/monbooru/monwire/worker"

// LoadCatalog is the taggers of the workers' catalogs; neither monbooru nor
// a worker fetches their URLs.
func LoadCatalog() []worker.CatalogEntry { return CurrentPool().Catalog() }
