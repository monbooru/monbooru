package gallery

import (
	"database/sql"
	"errors"

	"github.com/monbooru/monbooru/internal/db"
	"github.com/monbooru/monbooru/internal/models"
)

const MaxPluginDataKeys = 32

var ErrTooManyDataKeys = errors.New("a plugin keeps at most 32 keys in a gallery")

// SetPluginData writes plugin's key on every image named and counts them;
// an unknown image is skipped.
func SetPluginData(database *db.DB, plugin, key string, values map[int64]models.DataValue) (written int, err error) {
	err = db.InWriteTx(database.Write, func(tx *sql.Tx) error {
		var known bool
		if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM image_plugin_data WHERE plugin = ? AND key = ?)`, plugin, key).Scan(&known); err != nil {
			return err
		}
		if !known {
			var keys int
			if err := tx.QueryRow(`SELECT COUNT(DISTINCT key) FROM image_plugin_data WHERE plugin = ?`, plugin).Scan(&keys); err != nil {
				return err
			}
			if keys >= MaxPluginDataKeys {
				return ErrTooManyDataKeys
			}
		}
		stmt, err := tx.Prepare(`INSERT INTO image_plugin_data (image_id, plugin, key, num, text)
			SELECT id, ?, ?, ?, ? FROM images WHERE id = ?
			ON CONFLICT(image_id, plugin, key) DO UPDATE SET num = excluded.num, text = excluded.text`)
		if err != nil {
			return err
		}
		defer func() { _ = stmt.Close() }()
		for id, v := range values {
			res, err := stmt.Exec(plugin, key, v.Num, v.Text, id)
			if err != nil {
				return err
			}
			n, _ := res.RowsAffected()
			written += int(n)
		}
		return nil
	})
	return written, err
}

func DeletePluginData(database *db.DB, plugin, key string, imageID int64) error {
	_, err := database.Write.Exec(`DELETE FROM image_plugin_data WHERE image_id = ? AND plugin = ? AND key = ?`, imageID, plugin, key)
	return err
}

// PluginDataForImages is each image's values under PLUGIN.KEY.
func PluginDataForImages(database *db.DB, ids []int64) (map[int64]map[string]models.DataValue, error) {
	out := map[int64]map[string]models.DataValue{}
	err := db.Chunked(ids, 500, func(chunk []int64) error {
		in, args := db.InPlaceholders(chunk)
		type row struct {
			id   int64
			name string
			v    models.DataValue
		}
		rows, err := db.QueryAll(database.Read, db.ScanRow(func(r *row) []any { return []any{&r.id, &r.name, &r.v.Num, &r.v.Text} }),
			`SELECT image_id, plugin || '.' || key, num, text FROM image_plugin_data WHERE image_id IN (`+in+`)`, args...)
		for _, r := range rows {
			if out[r.id] == nil {
				out[r.id] = map[string]models.DataValue{}
			}
			out[r.id][r.name] = r.v
		}
		return err
	})
	return out, err
}

// CopyPluginData carries an image's values to another library, over what it
// holds there. left names those whose plugin has its keys there already.
func CopyPluginData(src, dst *db.DB, srcID, dstID int64) (left []string, err error) {
	type row struct {
		plugin, key string
		v           models.DataValue
	}
	rows, err := db.QueryAll(src.Read, db.ScanRow(func(r *row) []any { return []any{&r.plugin, &r.key, &r.v.Num, &r.v.Text} }),
		`SELECT plugin, key, num, text FROM image_plugin_data WHERE image_id = ? ORDER BY plugin, key`, srcID)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		_, err := SetPluginData(dst, r.plugin, r.key, map[int64]models.DataValue{dstID: r.v})
		if errors.Is(err, ErrTooManyDataKeys) {
			left = append(left, r.plugin+"."+r.key)
		} else if err != nil {
			return left, err
		}
	}
	return left, nil
}
