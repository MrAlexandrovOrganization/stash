package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"

	"stash/internal/model"
	"stash/internal/repository"
)

// Existing items predate receipts. Compare their actual bytes before linking
// an event. A matching name, time, size or thumbnail is never proof on its own.
func (s *svc) telegramMatch(ctx context.Context, meta model.UploadMeta) (*model.Item, error) {
	candidates, err := s.repo.TelegramCandidates(ctx, meta.Size, meta.FileUniqueID)
	if err != nil {
		return nil, err
	}
	for _, candidate := range candidates {
		original, err := s.files.Get(ctx, candidate.StoragePath)
		if err != nil {
			return nil, err
		}
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(original, candidate.Size+1))
		original.Close()
		if err != nil {
			return nil, err
		}
		if n != candidate.Size {
			return nil, errors.New("stored length mismatch")
		}
		if bytes.Equal(h.Sum(nil), meta.Telegram.SHA256[:]) {
			return candidate, nil
		}
		if candidate.FileUniqueID != nil && *candidate.FileUniqueID == meta.FileUniqueID {
			return nil, repository.ErrTelegramConflict
		}
	}
	return nil, nil
}
