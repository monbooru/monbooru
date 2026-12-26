package web

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/monbooru/monbooru/internal/core/collections"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monwire/plugin"
	"github.com/monbooru/monwire/tagname"
)

// The caller holds the gallery lock.
func (s *Library[C]) PluginSubject(r *http.Request, slot string) (plugins.Place, plugins.RelayScope, error) {
	at := plugins.Place{Values: map[string]string{
		plugin.VarGallery: s.ActiveGallery(),
		plugin.VarBackURL: r.Header.Get("HX-Current-URL"),
	}}
	var scope plugins.RelayScope
	d := s.Db()
	if d == nil {
		return at, scope, errors.New("no gallery is open")
	}
	number := func(key string) int64 {
		n, _ := strconv.ParseInt(r.FormValue(key), 10, 64)
		return n
	}
	switch slot {
	case plugin.SlotTagActions, plugin.SlotTagPanel:
		tag, err := s.TagSvc().GetTag(number("tag"))
		if err != nil {
			return at, scope, errors.New("no such tag")
		}
		scope.Tag = &plugins.TagScope{ID: tag.ID, Name: tag.Name, Category: tag.CategoryName}
		at.Values[plugin.VarTag] = tagname.Form(tag.CategoryName, tag.Name)
	case plugin.SlotCollectionActions:
		c, err := collections.CollectionByID(d, number("collection"))
		if err != nil {
			return at, scope, errors.New("no such collection")
		}
		scope.Collection = &plugins.CollectionScope{ID: c.ID, Name: c.Name}
		at.Values[plugin.VarCollection] = c.Name
	case plugin.SlotRelationsActions, plugin.SlotRelationsPanel:
		pair := []int64{number("a"), number("b")}
		if held, err := files.FileTypes(d, pair); err != nil || len(held) != 2 {
			return at, scope, errors.New("no such pair")
		}
		scope.Pair = &plugins.PairScope{A: pair[0], B: pair[1]}
		at.Values[plugin.VarA], at.Values[plugin.VarB] = r.FormValue("a"), r.FormValue("b")
	default:
		scope.ImageIDs = parseIDList(r.Form["ids"])
		switch len(scope.ImageIDs) {
		case 0:
			return at, scope, errors.New("no images selected")
		case 1:
			id := scope.ImageIDs[0]
			sha, fileType, err := files.ImageSHAAndType(d.Read, id)
			if err != nil {
				return at, scope, errors.New("no such image")
			}
			at.Values[plugin.VarImageID], at.Values[plugin.VarSHA256] = strconv.FormatInt(id, 10), sha
			at.FileType = fileType
		}
	}
	return at, scope, nil
}
