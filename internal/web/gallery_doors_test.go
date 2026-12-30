package web

import (
	"testing"

	"github.com/monbooru/monbooru/internal/core/checks"
)

var galleryCodePackages = []string{
	"github.com/monbooru/monbooru/internal/picture",
	"github.com/monbooru/monbooru/internal/lookup",
	"github.com/monbooru/monbooru/internal/core/item",
	"github.com/monbooru/monbooru/internal/core/collections",
	"github.com/monbooru/monbooru/internal/core/files",
}

var galleryDoorHelpers = []string{"ApplyImageEdit", "SourceMembershipAction", "setSourceText"}

var galleryCallsOutsideADoor = []string{
	"collections.CollectionsForImage",
	"corecollections.CollectionsForImage",
	"files.ContentDispositionFor",
	"files.DetectFileType",
	"files.FindFolder",
	"files.HashFile",
	"files.ImageIDBySHA",
	"files.ImageSHAAndType",
	"files.Md5File",
	"files.NamedInside",
	"files.PresentFileTypes",
	"files.ReceivedNaming",
	"files.RewrittenBy",
	"files.RootReadable",
	"files.SanitizeReceivedName",
	"files.SearchFolders",
	"picture.AnnotationsForImage",
	"picture.ChildIDsByParentURL",
	"picture.CollectionCBZMembers",
	"picture.CoverOrientation",
	"picture.DisplayDimensions",
	"picture.EnsureMangaPage",
	"picture.EnsureMangaPageView",
	"picture.EnsureMidRendition",
	"picture.ExtractGenerationMeta",
	"picture.ImageIDBySourceURL",
	"picture.IsFFmpegStill",
	"picture.IsVideoType",
	"picture.MagicFileType",
	"picture.MidRenditionSize",
	"picture.NeedsMidRendition",
	"picture.NeedsViewRendition",
	"picture.NormalizeImage",
	"picture.PreviewRefusal",
	"picture.ProbeDurationSeconds",
	"picture.ProbeVideoDimensions",
	"picture.ReadComicInfo",
	"picture.Rebuild",
	"picture.RenderStillFrame",
	"picture.SilentVideos",
	"picture.SourcesForImage",
	"picture.SourceSimilarityMatched",
	"picture.ThumbSize",
	"picture.ThumbnailPath",
	"picture.ValidExternalURL",
	"picture.ViewRenditionFor",
	"picture.ViewRenditionSize",
	"picture.WriteCollectionCBZ",
	"item.ExtFileType",
	"item.ImageRowColumns",
	"item.LookupFileType",
	"item.MediaKind",
	"item.MIMEForFileType",
	"item.PluginDataForImages",
	"item.ScanImageRow",
	"item.ValidDataKey",
	"lookup.Backends",
	"lookup.Due",
	"lookup.DueCount",
	"lookup.DueIDs",
	"lookup.ForImage",
	"lookup.SourcedIDs",
	"lookup.StandingOf",
	"lookup.Waiting",

	"picture.ApplyMetaTags",
	"picture.BackfillMetaTags",
	"picture.RemoveMetaTags",
	"picture.ResolveTagNames",

	"item.SetReadPage",
}

func TestGalleryCallsOutsideADoor(t *testing.T) {
	checks.CallsInADoor(t, []string{".", "../api", "../monloader"}, galleryCodePackages, galleryDoorHelpers, galleryCallsOutsideADoor)
}
