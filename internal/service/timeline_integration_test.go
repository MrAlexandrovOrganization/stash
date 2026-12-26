//go:build integration

package service

import (
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"stash/internal/model"
	"stash/internal/repository"
)

func TestTimelineReceiptsAndCursor(t *testing.T) {
	_, repo, files := uploadFixture(t)
	s := &svc{repo: repo, files: files}
	ctx := t.Context()
	at := func(seconds int64) time.Time { return time.Unix(1700000000+seconds, 0) }
	send := func(body, origin, album string, chat, msg, seconds int64) string {
		t.Helper()
		meta := uploadMeta("fixture.txt")
		meta.Size, meta.FileUniqueID = int64(len(body)), "fixture-"+body
		meta.Telegram = &model.TelegramReceipt{
			Origin: origin, ChatID: chat, MessageID: msg, MediaGroupID: album,
			SentAt: at(seconds), SHA256: sha256.Sum256([]byte(body)),
		}
		item, err := s.Upload(ctx, strings.NewReader(body), meta)
		if err != nil {
			t.Fatal(err)
		}
		return item.ID
	}
	read := func(limit int, cursor string, total int, ids ...string) []model.TimelineItem {
		t.Helper()
		p, err := s.Timeline(ctx, limit, cursor)
		if err != nil || p.Items == nil || p.Total != total || len(p.Items) != len(ids) {
			t.Fatalf("unexpected page: %#v %v", p, err)
		}
		for i, id := range ids {
			if p.Items[i].ID != id {
				t.Fatalf("item %d: got %s want %s", i, p.Items[i].ID, id)
			}
		}
		if p.NextCursor != "" && (len(ids) < limit || p.NextCursor != ids[len(ids)-1]) {
			t.Fatal("invalid next cursor")
		}
		return p.Items
	}
	read(24, "", 0)
	// Upload out of order. A recovered earlier send must displace the later
	// receipt, while repeating the same import must not add another card.
	first := send("one", "bot_api", "", 1, 200, 80)
	for range 2 {
		if send("one", "desktop_export", "album", 1, 10, 10) != first {
			t.Fatal("duplicate item")
		}
	}
	second := send("two", "telegram_web", "album", 1, 11, 12)
	otherChat := send("three", "desktop_export", "album", 2, 20, 12)
	otherNamespace := send("four", "bot_api", "album", 1, 25, 12)
	standalone := send("five", "bot_api", "", 1, 30, 12)
	older := send("six", "bot_api", "", 1, 3, 11)
	image := make([]float32, 512)
	image[0] = 1
	if err := repo.SetImageEmbedding(ctx, first, image); err != nil {
		t.Fatal(err)
	}
	p, err := s.Timeline(ctx, 4, "")
	if err != nil || p.NextCursor != first || p.Total != 6 {
		t.Fatalf("invalid first page: %#v, %v", p, err)
	}
	got := read(4, "", 6, standalone, otherNamespace, otherChat, first)
	if got[0].AlbumAt != nil || got[3].SentAt == nil || !got[3].SentAt.Equal(at(10)) ||
		got[3].AlbumAt == nil || !got[3].AlbumAt.Equal(at(12)) || !got[3].Indexed {
		t.Fatal("lost individual and album dates or index readiness")
	}
	send("new", "bot_api", "", 1, 201, 90)
	got = read(3, p.NextCursor, 7, second, older)
	if got[0].AlbumAt == nil || !got[0].AlbumAt.Equal(at(12)) ||
		got[0].SentAt == nil || !got[0].SentAt.Equal(at(12)) || got[0].Indexed {
		t.Fatal("lost second half of album")
	}
	read(4, older, 7)
	if _, err := s.Timeline(ctx, 4, uuid.NewString()); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("missing anchor: %v", err)
	}
	stored, err := repo.Get(ctx, first)
	if err != nil || stored.SentAt == nil || !stored.SentAt.Equal(at(80)) {
		t.Fatal("timeline rewrote the source")
	}
	// A conventional upload can replace a Telegram owner without changing ID.
	meta := uploadMeta("replacement.txt")
	meta.FileUniqueID = "fixture-one"
	replaced, err := s.Upload(ctx, strings.NewReader("abc"), meta)
	if err != nil || replaced.ID != first || replaced.StoragePath == stored.StoragePath {
		t.Fatalf("replacement failed: %v", err)
	}
	got = read(4, older, 7, first)
	if got[0].SentAt != nil || got[0].AlbumAt != nil || got[0].Indexed {
		t.Fatal("replacement inherited an old file's receipt or vector")
	}
}

//go:embed testdata/timeline.sql
var timelineFixtures string

func TestTimelineLegacyTail(t *testing.T) {
	db, repo, _ := uploadFixture(t)
	if _, err := db.Exec(t.Context(), timelineFixtures); err != nil {
		t.Fatal(err)
	}
	id := func(n int) string { return fmt.Sprintf("00000000-0000-0000-0000-%012d", n) }
	start := time.Now()
	page, err := repo.Timeline(t.Context(), 24, "")
	if err != nil || page.Total != 3000 || len(page.Items) != 24 || page.NextCursor != id(2975) {
		t.Fatalf("first page: %#v %v", page, err)
	}
	page, err = repo.Timeline(t.Context(), 4, id(3))
	t.Logf("first and tail pages for 3000 items: %s", time.Since(start))
	if err != nil || page.Total != 3000 || len(page.Items) != 4 || page.NextCursor != "" {
		t.Fatalf("tail: %#v %v", page, err)
	}
	for i, n := range []int{2, 1, 3000, 2999} {
		item := page.Items[i]
		if item.ID != id(n) || (item.SentAt == nil) != (i >= 2) {
			t.Fatalf("unexpected legacy ordering at %d: %#v", i, item)
		}
	}
}
