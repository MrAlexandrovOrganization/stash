package model

import "time"

// TimelineItem intentionally excludes receipt identities, storage keys, original
// file names, worker errors and Telegram download credentials.
type TimelineItem struct {
	ID              string     `json:"id"`
	Type            MediaType  `json:"type"`
	ContentType     string     `json:"content_type"`
	Size            int64      `json:"size"`
	Description     string     `json:"description"`
	OriginalCaption string     `json:"original_caption"`
	Tags            []string   `json:"tags"`
	Transcript      *string    `json:"transcript,omitempty"`
	AIDescription   *string    `json:"ai_description,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	SentAt          *time.Time `json:"sent_at,omitempty"`
	AlbumAt         *time.Time `json:"album_at,omitempty"`
	Indexed         bool       `json:"indexed"`
}

type TimelinePage struct {
	Items      []TimelineItem `json:"items"`
	Total      int            `json:"total"`
	NextCursor string         `json:"next_cursor"`
}
