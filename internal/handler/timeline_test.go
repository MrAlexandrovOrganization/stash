package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"stash/internal/model"
	"stash/internal/repository"
	"stash/internal/service"
)

const timelineID = "9add5c92-8f8e-4abe-9349-22a7544344b0"

type timelineService struct {
	service.Service
	limit  int
	cursor string
	err    error
}

func (s *timelineService) Timeline(_ context.Context, limit int, cursor string) (*model.TimelinePage, error) {
	s.limit, s.cursor = limit, cursor
	now := time.Unix(1700000000, 0)
	return &model.TimelinePage{
		Items: []model.TimelineItem{{ID: timelineID, SentAt: &now, AlbumAt: &now}},
		Total: 2, NextCursor: timelineID,
	}, s.err
}

func TestTimelineHTTP(t *testing.T) {
	svc := &timelineService{}
	mux := http.NewServeMux()
	New(svc).Register(mux)
	request := func(query string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/items/timeline"+query, nil))
		if w.Code != status || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("status %d for %q", w.Code, query)
		}
		return w.Body.String()
	}
	for _, query := range []string{"?limit=-1", "?limit=0", "?limit=101", "?limit=no", "?limit=1&limit=2", "?cursor=bad", "?cursor=%xx", "?cursor=&cursor=" + timelineID} {
		request(query, 400)
	}
	if svc.limit != 0 {
		t.Fatal("invalid pagination called service")
	}
	request("", 200)
	if svc.limit != 24 || svc.cursor != "" {
		t.Fatal("default page")
	}
	body := request("?limit=1&cursor="+timelineID, 200)
	if svc.limit != 1 || svc.cursor != timelineID {
		t.Fatal("pagination not forwarded")
	}
	var page model.TimelinePage
	if err := json.Unmarshal([]byte(body), &page); err != nil || page.Total != 2 || page.NextCursor != timelineID ||
		len(page.Items) != 1 || page.Items[0].SentAt == nil || page.Items[0].AlbumAt == nil || !strings.Contains(body, `"indexed":false`) {
		t.Fatalf("timeline response: %s", body)
	}
	for _, key := range []string{"storage_path", "message_id", "chat_id", "telegram_file_id", "file_unique_id", "media_group_id", "source", "file_name", "sha256"} {
		if strings.Contains(body, key) {
			t.Fatalf("unexpected key %s", key)
		}
	}
	svc.err = repository.ErrNotFound
	request("?cursor="+timelineID, 409)
	svc.err = errors.New("private details")
	if strings.Contains(request("", 500), "private") {
		t.Fatal("internal error leaked")
	}
}
