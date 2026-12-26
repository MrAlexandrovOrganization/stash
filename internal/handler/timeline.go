package handler

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"

	"github.com/google/uuid"

	"stash/internal/repository"
)

func (h *Handler) timeline(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["cursor"]) > 1 {
		writeErr(w, http.StatusBadRequest, "invalid pagination")
		return
	}
	limit := 24
	if q.Has("limit") {
		n, err := strconv.Atoi(q.Get("limit"))
		if err != nil || n < 1 || n > 100 || len(q["limit"]) != 1 {
			writeErr(w, http.StatusBadRequest, "invalid limit")
			return
		}
		limit = n
	}
	cursor := q.Get("cursor")
	if cursor != "" {
		id, err := uuid.Parse(cursor)
		if err != nil || id.String() != cursor {
			writeErr(w, http.StatusBadRequest, "invalid cursor")
			return
		}
	}
	page, err := h.svc.Timeline(r.Context(), limit, cursor)
	if errors.Is(err, repository.ErrNotFound) {
		writeErr(w, http.StatusConflict, "refresh timeline")
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "timeline read failed")
		writeErr(w, http.StatusInternalServerError, "timeline unavailable")
		return
	}
	writeJSON(w, http.StatusOK, page)
}
