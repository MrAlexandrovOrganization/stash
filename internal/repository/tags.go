package repository

import (
	"context"
	_ "embed"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"stash/internal/model"
)

var (
	ErrTagConflict = errors.New("stale item tags")
	//go:embed sql/lock_item_tags.sql
	lockItemTagsSQL string
	//go:embed sql/update_item_tags.sql
	updateItemTagsSQL string
	//go:embed sql/tag_suggestions.sql
	tagSuggestionsTemplate string
	//go:embed sql/tag_labels.sql
	tagLabelsSQL string
	//go:embed sql/tag_filter.sql
	tagFilterSQL      string
	tagSuggestionsSQL = strings.ReplaceAll(tagSuggestionsTemplate, "/* tag_labels */", tagLabelsSQL)
)

func (r *postgres) TagSuggestions(ctx context.Context, prefix string) ([]string, error) {
	rows, err := r.db.Query(ctx, tagSuggestionsSQL, prefix)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (r *postgres) UpdateTags(ctx context.Context, u model.TagUpdate) ([]model.ItemTags, error) {
	if err := u.Validate(); err != nil {
		return nil, err
	}
	ids := make([]string, len(u.Items))
	positions := make(map[string]int, len(ids))
	for i, v := range u.Items {
		ids[i] = v.ID
		positions[v.ID] = i
	}
	result := make([]model.ItemTags, len(ids))
	err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		// All writers acquire row locks in stable ID order, even when two
		// clients submit overlapping selections in opposite display orders.
		rows, err := tx.Query(ctx, lockItemTagsSQL, ids)
		if err != nil {
			return err
		}
		defer rows.Close()
		var batch pgx.Batch
		stale, found := false, 0
		for rows.Next() {
			var item model.ItemTags
			if err := rows.Scan(&item.ID, &item.UpdatedAt, &item.Tags); err != nil {
				return err
			}
			i := positions[item.ID]
			expected := u.Items[i].UpdatedAt
			if expected.After(item.UpdatedAt) {
				return ErrTagConflict
			}
			stale = stale || !item.UpdatedAt.Equal(expected)
			updated := u.Apply(item.Tags)
			result[i] = item
			found++
			if !slices.Equal(updated, item.Tags) {
				result[i].Tags = updated
				batch.Queue(updateItemTagsSQL, item.ID, updated).QueryRow(func(row pgx.Row) error {
					return row.Scan(&result[i].UpdatedAt)
				})
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		// With no replay ledger, accept an earlier timestamp only for a
		// fully satisfied selection. Never apply just the remaining subset.
		if found != len(ids) || stale && batch.Len() != 0 {
			return ErrTagConflict
		}
		if batch.Len() == 0 {
			return nil
		}
		return tx.SendBatch(ctx, &batch).Close()
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// Only embedded SQL and fixed positional parameter names are composed here.
// The caller's tag text always travels in a bound text[] parameter.
func withTagFilter(query, include, exclude string) string {
	body := strings.NewReplacer("/* include */", include, "/* exclude */", exclude, "/* tag_labels */", tagLabelsSQL).Replace(tagFilterSQL)
	return strings.ReplaceAll(query, "/* tag_filter */", body)
}

func tagKeys(tags []string) []string {
	keys := make([]string, len(tags))
	for i, raw := range tags {
		if _, key, ok := model.ParseTag(raw); ok {
			keys[i] = key
		} else {
			keys[i] = strings.ToLower(raw)
		}
	}
	return keys
}
