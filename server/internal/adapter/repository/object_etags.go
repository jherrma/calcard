package repository

import (
	"context"

	"gorm.io/gorm"
)

// etagLookupChunk bounds the paths of one IN (...) list: well below SQLite's
// variable limit and PostgreSQL's, and short enough to stay index lookups.
const etagLookupChunk = 500

// objectETags reads path -> ETag of the live rows of model whose collection
// column equals collectionID and, when paths is not nil, whose path is in
// paths (#268, finding 3). Only the two columns are selected; rows are read in
// id order and the first row of a path wins, as a First() by path would.
func objectETags(ctx context.Context, db *gorm.DB, model interface{}, collectionColumn string, collectionID uint, paths []string) (map[string]string, error) {
	out := map[string]string{}
	read := func(subset []string) error {
		var rows []struct {
			Path string
			ETag string
		}
		q := db.WithContext(ctx).Model(model).Select("path", "e_tag").Where(collectionColumn+" = ?", collectionID)
		if subset != nil {
			q = q.Where("path IN ?", subset)
		}
		if err := q.Order("id").Find(&rows).Error; err != nil {
			return err
		}
		for _, r := range rows {
			if _, seen := out[r.Path]; !seen {
				out[r.Path] = r.ETag
			}
		}
		return nil
	}
	if paths == nil {
		return out, read(nil)
	}
	for start := 0; start < len(paths); start += etagLookupChunk {
		end := min(start+etagLookupChunk, len(paths))
		if err := read(paths[start:end]); err != nil {
			return nil, err
		}
	}
	return out, nil
}
