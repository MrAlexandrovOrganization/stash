package handler

import (
	"context"
	"errors"
	"net/http"
	"time"

	"stash/internal/media"
	"stash/internal/model"
	"stash/internal/repository"
)

func (h *Handler) preview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	// The coordinator also serves Telegram. Queue before opening MinIO
	// objects and run at most one decoder in its 512 MiB container.
	select {
	case h.previewSlot <- struct{}{}:
		defer func() { <-h.previewSlot }()
	case <-ctx.Done():
		writeErr(w, http.StatusServiceUnavailable, "preview busy")
		return
	}
	rc, item, err := h.svc.GetFile(ctx, r.PathValue("id"))
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		writeErr(w, http.StatusServiceUnavailable, "preview unavailable")
		return
	}
	defer rc.Close()
	switch item.Type {
	case model.MediaTypeImage, model.MediaTypeGIF, model.MediaTypeVideo:
	default:
		writeErr(w, http.StatusUnsupportedMediaType, "no visual preview")
		return
	}
	data, err := media.Preview(ctx, rc, item.Size)
	if err != nil {
		if ctx.Err() != nil {
			writeErr(w, http.StatusServiceUnavailable, "preview timed out")
			return
		}
		writeErr(w, http.StatusUnprocessableEntity, "no visual preview")
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}
