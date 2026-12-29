package core

import (
	"testing"

	"github.com/monbooru/monbooru/internal/core/checks"
)

var galleryCodePackages = []string{core + "/item", core + "/collections", core + "/files"}

var doorFolders = []string{"api", "plugins", "web"}

var galleryDoorHelpers = []string{"ApplyImageEdit", "SourceMembershipAction"}

var galleryCallsOutsideADoor = []string{
	"collections.CollectionByID",
	"collections.CollectionCeilingHidden",
	"collections.CollectionHiddenOrderedIDs",
	"collections.CollectionMemberIDs",
	"collections.CollectionMembers",
	"collections.CollectionNavs",
	"collections.CollectionSamples",
	"collections.CountCollections",
	"collections.ListCollections",

	"files.CanonicalGone",
	"files.FileTypes",
	"files.FindFolder",
	"files.FolderPath",
	"files.Follows",
	"files.ImageSHAAndType",
	"files.IngestNaming",
	"files.MediumArtifacts",
	"files.NamedInside",
	"files.NewBoundary",
	"files.NewZipNamer",
	"files.ParseBatchRenameTemplate",
	"files.ParseNameTemplate",
	"files.PlannedPath",
	"files.PruneOrphanThumbnails",
	"files.ReceivedNaming",
	"files.RemoveEmptyDirs",
	"files.RewrittenBy",
	"files.SameFolder",
	"files.ScanEmptyDirs",
	"files.SearchFolders",
	"files.SuppressesIngest",
	"files.TruncateFilename",

	"item.ExistingImageIDs",
	"item.ImageRowColumns",
	"item.MediaKind",
	"item.NaturalLess",
	"item.ScanImageRow",
	"item.SetNote",
	"item.SupportedMIMETypes",
}

func TestGalleryCallsOutsideADoor(t *testing.T) {
	checks.CallsInADoor(t, doorFolders, galleryCodePackages, galleryDoorHelpers, galleryCallsOutsideADoor)
}
