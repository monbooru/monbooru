package collections

import "github.com/monbooru/monbooru/internal/core/db"

// RenameCollectionFindRelations carries the opt-in to the new label. On a
// merge the target's own flag wins; the DELETE is merge-only, since on a
// case-only rename it would match the recased row.
func RenameCollectionFindRelations(database *db.DB, oldName, newName string, merging bool) error {
	if _, err := database.Write.Exec(`UPDATE OR IGNORE collection_find_relations SET name = ? WHERE name = ?`, newName, oldName); err != nil {
		return err
	}
	if !merging {
		return nil
	}
	return SetCollectionFindRelations(database, oldName, false)
}
