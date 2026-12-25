package repository

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"stash/internal/model"
)

var ErrTelegramConflict = errors.New("telegram identity conflicts with saved media")

func (r *postgres) TelegramCandidates(ctx context.Context, size int64, unique string) ([]*model.Item, error) {
	rows, err := r.db.Query(ctx, fmt.Sprintf(uploadSQL("telegram_candidates"), itemColumns), size, unique)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []*model.Item
	for rows.Next() {
		item, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// SaveTelegram is insert-only. The ordinary upload path can replace an owner,
// so recheck its immutable storage key after the read outside this transaction.
func (r *postgres) SaveTelegram(ctx context.Context, item, match *model.Item, t model.TelegramReceipt) (*model.Item, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	keys := []string{fmt.Sprintf("msg:%t:%d:%d", t.Origin == "bot_api", t.ChatID, t.MessageID), fmt.Sprintf("sha:%x", t.SHA256)}
	if item.FileUniqueID != nil {
		keys = append(keys, *item.FileUniqueID)
	}
	for _, key := range keys {
		if _, err = tx.Exec(ctx, uploadSQL("identity_lock"), key); err != nil {
			return nil, err
		}
	}
	var id *string
	var path, group, caption string
	var digest []byte
	var sent time.Time
	err = tx.QueryRow(ctx, uploadSQL("telegram_previous"), t.Origin, t.ChatID, t.MessageID).Scan(&id, &path, &digest, &sent, &group, &caption)
	previous := err == nil
	if previous {
		if id == nil || !bytes.Equal(digest, t.SHA256[:]) || !sent.Equal(t.SentAt) || group != t.MediaGroupID || caption != item.OriginalCaption {
			return nil, ErrTelegramConflict
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	} else if match != nil {
		id, path = &match.ID, match.StoragePath
	} else {
		// Another request may have committed between the candidate scan and lock.
		err = tx.QueryRow(ctx, uploadSQL("telegram_digest"), t.SHA256[:]).Scan(&id, &path)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	var saved *model.Item
	if id != nil {
		saved, err = scanItem(tx.QueryRow(ctx, fmt.Sprintf(uploadSQL("telegram_existing"), itemColumns), *id, path))
		if errors.Is(err, ErrNotFound) {
			return nil, ErrTelegramConflict
		}
		if err != nil {
			return nil, err
		}
		// A concurrent loser leaves its unused reservation for the existing GC.
	} else {
		if item.FileUniqueID != nil {
			var owner string
			var created time.Time
			err = tx.QueryRow(ctx, uploadSQL("owner"), *item.FileUniqueID).Scan(&owner, &path, &created)
			if err == nil {
				return nil, ErrTelegramConflict
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return nil, err
			}
		}
		if err = tx.QueryRow(ctx, uploadSQL("lock"), item.StoragePath).Scan(&path); err != nil {
			return nil, err
		}
		saved, err = scanItem(tx.QueryRow(ctx, fmt.Sprintf(uploadSQL("telegram_insert"), itemColumns), item.ID, string(item.Type), item.FileName, item.ContentType, item.Size, item.StoragePath, item.Description, item.Tags, item.Source, item.OriginalCaption, item.FileUniqueID, item.CreatedAt, item.UpdatedAt, t.SentAt, t.FileID))
		if err != nil {
			return nil, err
		}
		if _, err = tx.Exec(ctx, uploadSQL("forget"), item.StoragePath); err != nil {
			return nil, err
		}
	}
	if !previous {
		_, err = tx.Exec(ctx, uploadSQL("telegram_receipt"), t.Origin, t.ChatID, t.MessageID, t.SentAt, t.MediaGroupID, item.OriginalCaption, item.FileUniqueID, t.SHA256[:], saved.ID, saved.StoragePath, saved.ID == item.ID)
		if err != nil {
			return nil, err
		}
	}
	return saved, tx.Commit(ctx)
}
