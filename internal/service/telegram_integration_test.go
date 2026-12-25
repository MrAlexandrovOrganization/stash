//go:build integration

package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"stash/internal/model"
	"stash/internal/repository"
)

func TestTelegramConcurrentRetriesAndLegacy(t *testing.T) {
	db, repo, files := uploadFixture(t)
	s := &svc{repo: repo, files: files}
	ctx := context.Background()
	legacy := mustUpload(t, repo, files, "original.txt", "abc")
	meta := uploadMeta("changed.txt")
	meta.OriginalCaption = "new"
	meta.Telegram = &model.TelegramReceipt{Origin: "bot_api", ChatID: 11, MessageID: 22, SentAt: time.Unix(1700000000, 0), FileID: "new-id", SHA256: sha256.Sum256([]byte("abc"))}
	got, err := s.Upload(ctx, strings.NewReader("abc"), meta)
	if err != nil || got.ID != legacy.ID || got.StoragePath != legacy.StoragePath || got.OriginalCaption != "" || got.SentAt != nil || !got.CreatedAt.Equal(legacy.CreatedAt) || got.FileName != legacy.FileName || files.count() != 1 {
		t.Fatalf("legacy changed: %v", err)
	}
	meta.Telegram.SHA256 = sha256.Sum256([]byte("def"))
	if _, err := s.Upload(ctx, strings.NewReader("def"), meta); !errors.Is(err, repository.ErrTelegramConflict) {
		t.Fatalf("changed file: %v", err)
	}
	meta.FileUniqueID = "next-id"
	meta.Telegram.MessageID++
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m := meta
			event := *m.Telegram
			event.MessageID += int64(i % 2)
			m.Telegram = &event
			if _, err := s.Upload(ctx, strings.NewReader("def"), m); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	var items, events int
	if err := db.QueryRow(ctx, "SELECT (SELECT count(*) FROM items),count(*) FROM telegram_receipts").Scan(&items, &events); err != nil || items != 2 || events != 3 {
		t.Fatalf("items=%d events=%d err=%v", items, events, err)
	}
	item, err := repo.GetByFileUniqueID(ctx, meta.FileUniqueID)
	if err != nil || item.TelegramFileID == nil || *item.TelegramFileID != "new-id" || item.SentAt == nil || !item.SentAt.Equal(meta.Telegram.SentAt) {
		t.Fatalf("missing telegram metadata: %v", err)
	}
	if err = s.Delete(ctx, item.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Upload(ctx, strings.NewReader("def"), meta); !errors.Is(err, repository.ErrTelegramConflict) {
		t.Fatalf("deleted item replay: %v", err)
	}
}
