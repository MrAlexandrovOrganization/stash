package handler

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"stash/internal/model"
	"stash/internal/repository"
	"stash/internal/service"
)

type Handler struct {
	svc         service.Service
	previewSlot chan struct{}
}

func New(svc service.Service) *Handler {
	return &Handler{svc: svc, previewSlot: make(chan struct{}, 1)}
}

func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /items", h.upload)
	mux.HandleFunc("POST /telegram/items", h.upload)
	mux.HandleFunc("GET /items", h.search)
	mux.HandleFunc("GET /items/page", h.searchPage)
	mux.HandleFunc("GET /items/timeline", h.timeline)
	mux.HandleFunc("GET /items/tags", h.tagSuggestions)
	mux.HandleFunc("POST /items/tags/update", h.updateTags)
	mux.HandleFunc("GET /items/{id}", h.getItem)
	mux.HandleFunc("GET /items/{id}/file", h.getFile)
	mux.HandleFunc("GET /items/{id}/preview", h.preview)
	mux.HandleFunc("DELETE /items/{id}", h.deleteItem)
	mux.HandleFunc("PATCH /items/{id}", h.updateItem)
	mux.HandleFunc("POST /items/{id}/describe", h.describeItem)
	mux.HandleFunc("GET /similar", h.similar)
	mux.HandleFunc("POST /similar", h.similar)
}

func (h *Handler) upload(w http.ResponseWriter, r *http.Request) {
	telegram := r.Pattern == "POST /telegram/items"
	budget := int64(100 << 20)
	if telegram {
		budget = 2 << 20
		r.Body = http.MaxBytesReader(w, r.Body, 513<<20)
	}
	if err := r.ParseMultipartForm(budget); err != nil {
		if telegram {
			writeErr(w, 400, "invalid telegram upload")
			return
		}
		writeErr(w, http.StatusBadRequest, "parse form: "+err.Error())
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "file field required")
		return
	}
	defer file.Close()

	contentType := header.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	meta := model.UploadMeta{
		Type:            detectMediaType(header, contentType),
		FileName:        header.Filename,
		ContentType:     contentType,
		Size:            header.Size,
		Description:     r.FormValue("description"),
		Tags:            parseTags(r.FormValue("tags")),
		Source:          r.FormValue("source"),
		OriginalCaption: r.FormValue("original_caption"),
		FileUniqueID:    r.FormValue("file_unique_id"),
	}

	if telegram {
		meta.Telegram, err = telegramReceipt(r, file, header.Size)
		if err != nil {
			writeErr(w, 400, "invalid telegram receipt")
			return
		}
		meta.FileUniqueID = r.PostForm.Get("file_unique_id")
		if r.PostForm.Get("media_type") == "animation" {
			meta.Type = model.MediaTypeGIF
		}
	}
	item, err := h.svc.Upload(r.Context(), file, meta)
	if errors.Is(err, repository.ErrTelegramConflict) {
		writeErr(w, 409, "telegram identity conflict")
		return
	}
	if telegram && err != nil {
		writeErr(w, 500, "telegram upload failed")
		return
	}
	if err != nil {
		slog.Error("upload", "error", err)
		writeErr(w, http.StatusInternalServerError, "upload failed")
		return
	}

	writeJSON(w, http.StatusCreated, item)
}

func (h *Handler) search(w http.ResponseWriter, r *http.Request) {
	q := model.SearchQuery{
		Text:        r.URL.Query().Get("q"),
		Tags:        parseTags(r.URL.Query().Get("tags")),
		ExcludeTags: parseTags(r.URL.Query().Get("exclude_tags")),
	}
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			q.Limit = n
		}
	}
	if v := r.URL.Query().Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			q.Offset = n
		}
	}
	items, err := h.svc.Search(r.Context(), q)
	if err != nil {
		slog.Error("search", "error", err)
		writeErr(w, http.StatusInternalServerError, "search failed")
		return
	}
	if items == nil {
		items = []*model.Item{}
	}
	writeListJSON(w, r, items)
}

func (h *Handler) searchPage(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	q := model.SearchQuery{Text: strings.TrimSpace(values.Get("q")), Tags: parseTags(values.Get("tags")), ExcludeTags: parseTags(values.Get("exclude_tags")), Limit: 10}
	for key, target := range map[string]*int{"limit": &q.Limit, "offset": &q.Offset} {
		if values.Has(key) {
			n, err := strconv.Atoi(values.Get(key))
			if err != nil || n < 0 || (key == "limit" && (n == 0 || n > 100)) || (key == "offset" && n > 1000000) {
				writeErr(w, http.StatusBadRequest, "invalid pagination")
				return
			}
			*target = n
		}
	}
	if len(q.Text) > 2000 || len(q.Tags) > 50 || len(q.ExcludeTags) > 50 {
		writeErr(w, http.StatusBadRequest, "query too large")
		return
	}
	page, err := h.svc.SearchPage(r.Context(), q)
	if err != nil {
		slog.ErrorContext(r.Context(), "search page failed")
		writeErr(w, http.StatusInternalServerError, "search failed")
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (h *Handler) getItem(w http.ResponseWriter, r *http.Request) {
	item, err := h.svc.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "get failed")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (h *Handler) getFile(w http.ResponseWriter, r *http.Request) {
	rc, item, err := h.svc.GetFile(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "get file failed")
		return
	}
	defer rc.Close()

	w.Header().Set("Content-Type", item.ContentType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": item.FileName}))
	w.Header().Set("Cache-Control", "private, no-store")
	// MinIO objects are seekable. ServeContent streams only the requested
	// bytes, including AVPlayer's initial range probe and subsequent seeks.
	if file, ok := rc.(io.ReadSeeker); ok {
		if strings.Contains(r.Header.Get("Range"), ",") {
			writeErr(w, http.StatusRequestedRangeNotSatisfiable, "only single ranges supported")
			return
		}
		http.ServeContent(w, r, "", item.UpdatedAt, file)
		return
	}
	if _, err := io.Copy(w, rc); err != nil {
		slog.ErrorContext(r.Context(), "stream file failed")
	}
}

func (h *Handler) deleteItem(w http.ResponseWriter, r *http.Request) {
	err := h.svc.Delete(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		slog.Error("delete", "error", err)
		writeErr(w, http.StatusInternalServerError, "delete failed")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) updateItem(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Description    *string  `json:"description"`
		Tags           []string `json:"tags"`
		Transcript     *string  `json:"transcript"`
		TelegramFileID *string  `json:"telegram_file_id"`
		FileUniqueID   *string  `json:"file_unique_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	meta := model.UpdateMeta{
		Description:    body.Description,
		Tags:           body.Tags,
		Transcript:     body.Transcript,
		TelegramFileID: body.TelegramFileID,
		FileUniqueID:   body.FileUniqueID,
	}
	item, err := h.svc.Update(r.Context(), r.PathValue("id"), meta)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		slog.Error("update", "error", err)
		writeErr(w, http.StatusInternalServerError, "update failed")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// similar handles hybrid similarity search:
//   - GET  /similar?q=<text>&item=<id>&limit=&tw=&iw=  (text and/or similar-to-item)
//   - POST /similar (multipart, field "image")          (similar-to-uploaded-image)
func (h *Handler) similar(w http.ResponseWriter, r *http.Request) {
	req := model.SimilarRequest{}
	switch r.Method {
	case http.MethodGet:
		req.Text = r.URL.Query().Get("q")
		req.Tags = parseTags(r.URL.Query().Get("tags"))
		req.ExcludeTags = parseTags(r.URL.Query().Get("exclude_tags"))
		req.ItemID = r.URL.Query().Get("item")
		if v := r.URL.Query().Get("limit"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				req.Limit = n
			}
		}
		if v := r.URL.Query().Get("offset"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				req.Offset = n
			}
		}
		if v := r.URL.Query().Get("tw"); v != "" {
			if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
				req.TextWeight = f
			}
		}
		if v := r.URL.Query().Get("iw"); v != "" {
			if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
				req.ImageWeight = f
			}
		}
	case http.MethodPost:
		if err := r.ParseMultipartForm(50 << 20); err != nil {
			writeErr(w, http.StatusBadRequest, "parse form: "+err.Error())
			return
		}
		f, _, err := r.FormFile("image")
		if err != nil {
			writeErr(w, http.StatusBadRequest, "image field required")
			return
		}
		defer f.Close()
		data, err := io.ReadAll(f)
		if err != nil {
			slog.ErrorContext(r.Context(), "similar image read failed")
			writeErr(w, http.StatusInternalServerError, "read image failed")
			return
		}
		req.ImageBytes = data
		if v := r.FormValue("limit"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				req.Limit = n
			}
		}
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if req.Text == "" && req.ItemID == "" && len(req.ImageBytes) == 0 {
		writeErr(w, http.StatusBadRequest, "provide q, item or image")
		return
	}

	items, err := h.svc.Similar(r.Context(), req)
	if err != nil {
		if errors.Is(err, service.ErrIndexPending) {
			writeErr(w, http.StatusConflict, "media index pending")
			return
		}
		if errors.Is(err, service.ErrSearchUnavailable) {
			writeErr(w, http.StatusServiceUnavailable, "search temporarily unavailable")
			return
		}
		slog.ErrorContext(r.Context(), "similar search failed")
		writeErr(w, http.StatusInternalServerError, "similar search failed")
		return
	}
	if items == nil {
		items = []*model.Item{}
	}
	writeListJSON(w, r, items)
}

// describeItem triggers on-demand AI description generation for one item.
// Generation runs asynchronously; the client polls GET /items/{id} for the
// result (ai_description set) or failure (ai_description_error set).
func (h *Handler) describeItem(w http.ResponseWriter, r *http.Request) {
	item, err := h.svc.Describe(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if errors.Is(err, service.ErrNotDescribable) || errors.Is(err, service.ErrVisionDisabled) {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		slog.Error("describe", "error", err)
		writeErr(w, http.StatusInternalServerError, "describe failed")
		return
	}
	writeJSON(w, http.StatusAccepted, item)
}

func detectMediaType(header *multipart.FileHeader, contentType string) model.MediaType {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(header.Filename), "."))
	switch ext {
	case "jpg", "jpeg", "png", "webp", "heic", "bmp":
		return model.MediaTypeImage
	case "gif":
		return model.MediaTypeGIF
	case "mp4", "mov", "avi", "mkv", "webm":
		return model.MediaTypeVideo
	}
	mediaType, _, _ := mime.ParseMediaType(contentType)
	switch {
	case strings.HasPrefix(mediaType, "image/gif"):
		return model.MediaTypeGIF
	case strings.HasPrefix(mediaType, "image/"):
		return model.MediaTypeImage
	case strings.HasPrefix(mediaType, "video/"):
		return model.MediaTypeVideo
	}
	return model.MediaTypeDocument
}

func parseTags(s string) []string {
	if s == "" {
		return nil
	}
	var tags []string
	for part := range strings.SplitSeq(s, ",") {
		if t := strings.TrimSpace(part); t != "" {
			tags = append(tags, t)
		}
	}
	return tags
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("write json", "error", err)
	}
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
