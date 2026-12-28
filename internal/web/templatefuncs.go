package web

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/web"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/moncore/app/link"
)

var monloaderOffReasons = map[string]string{
	link.ConnPaused:       "monloader is paused",
	link.ConnRejected:     "monloader rejected the token",
	link.ConnUnconfigured: "monloader has no address",
}

func monloaderOffReason(conn string) string {
	return cmp.Or(monloaderOffReasons[conn], "monloader is not responding")
}

// The result carries its own separator: a bare space when the post
// published nothing.
func upgradeCompare(s models.ImageSource, img item.Image) string {
	post := web.FileFacts(s.PostWidth, s.PostHeight, s.PostExt, s.PostSize)
	if post == "" {
		return " "
	}
	label := cmp.Or(s.Site, "the post")
	pad := max(len("yours"), len(label)) + 2
	pic := models.PictureOf(img)
	return fmt.Sprintf("\n\n%-*s%s\n%-*s%s\n\n",
		pad, "yours", web.FileFacts(web.DerefOr(pic.Width), web.DerefOr(pic.Height), strings.ToLower(img.FileType), img.FileSize),
		pad, label, post)
}
