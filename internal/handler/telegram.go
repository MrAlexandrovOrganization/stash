package handler

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"time"

	"stash/internal/model"
)

// Only the new route interprets these fields. Old clients retain their
// existing upload contract. Ignore URL query parameters for provenance.
func telegramReceipt(r *http.Request, file multipart.File, size int64) (*model.TelegramReceipt, error) {
	invalid := errors.New("invalid telegram receipt")
	f := r.PostForm
	chat, err := strconv.ParseInt(f.Get("telegram_chat_id"), 10, 64)
	if err != nil || chat == 0 {
		return nil, invalid
	}
	msg, err := strconv.ParseInt(f.Get("telegram_message_id"), 10, 64)
	if err != nil || msg <= 0 {
		return nil, invalid
	}
	sent, err := time.Parse(time.RFC3339, f.Get("telegram_sent_at"))
	if err != nil || sent.Unix() < 1375315200 || sent.After(time.Now().Add(5*time.Minute)) || sent.Nanosecond() != 0 {
		return nil, invalid
	}
	t := &model.TelegramReceipt{ChatID: chat, MessageID: msg, SentAt: sent.UTC(), Origin: f.Get("telegram_origin"), FileID: f.Get("telegram_file_id"), MediaGroupID: f.Get("telegram_media_group_id")}
	if t.Origin == "" {
		t.Origin = "bot_api"
	}
	switch t.Origin {
	case "bot_api":
		if t.FileID == "" || f.Get("file_unique_id") == "" {
			return nil, invalid
		}
	case "desktop_export", "telegram_web":
		if t.FileID != "" || chat <= 0 {
			return nil, invalid
		}
	default:
		return nil, invalid
	}
	if size <= 0 || size > 512<<20 || len(t.MediaGroupID) > 128 || len(t.FileID) > 4096 || len(f.Get("file_unique_id")) > 512 {
		return nil, invalid
	}
	hash := sha256.New()
	if n, err := io.Copy(hash, file); err != nil || n != size {
		return nil, invalid
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	copy(t.SHA256[:], hash.Sum(nil))
	if t.Origin != "bot_api" && f.Get("sha256") != hex.EncodeToString(t.SHA256[:]) {
		return nil, invalid
	}
	return t, nil
}
