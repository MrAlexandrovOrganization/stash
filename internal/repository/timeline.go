package repository

import (
	"context"
	_ "embed"

	"stash/internal/model"
)

//go:embed sql/timeline.sql
var timelineSQL string

func (r *postgres) Timeline(ctx context.Context, limit int, cursor string) (*model.TimelinePage, error) {
	rows, err := r.db.Query(ctx, timelineSQL, limit, cursor)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	page := &model.TimelinePage{Items: []model.TimelineItem{}}
	var position int
	for rows.Next() {
		var item model.TimelineItem
		if err := rows.Scan(&item.ID, &item.Type, &item.ContentType, &item.Size,
			&item.Description, &item.OriginalCaption, &item.Tags, &item.Transcript,
			&item.AIDescription, &item.CreatedAt, &item.UpdatedAt, &item.SentAt,
			&item.AlbumAt, &item.Indexed, &page.Total, &position); err != nil {
			return nil, err
		}
		if item.ID != cursor {
			page.Items = append(page.Items, item)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if cursor != "" && position == 0 {
		return nil, ErrNotFound
	}
	if position < page.Total && len(page.Items) != 0 {
		page.NextCursor = page.Items[len(page.Items)-1].ID
	}
	return page, nil
}
