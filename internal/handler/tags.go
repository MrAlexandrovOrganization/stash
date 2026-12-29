package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"time"
	"unicode/utf8"

	"stash/internal/model"
	"stash/internal/repository"
)

func (h *Handler) tagSuggestions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(values) > 0 && (len(values) != 1 || len(values["q"]) != 1) {
		writeErr(w, http.StatusBadRequest, "invalid tag prefix")
		return
	}
	prefix, err := model.TagPrefix(values.Get("q"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid tag prefix")
		return
	}
	tags, err := h.svc.TagSuggestions(r.Context(), prefix)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "tag suggestions unavailable")
		return
	}
	if tags == nil {
		tags = []string{}
	}
	writeJSON(w, http.StatusOK, map[string][]string{"tags": tags})
}

func (h *Handler) updateTags(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil || r.URL.RawQuery != "" || !utf8.Valid(raw) {
		writeErr(w, http.StatusBadRequest, "invalid tag update")
		return
	}
	update, err := decodeTagUpdate(raw)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid tag update")
		return
	}
	result, err := h.svc.UpdateTags(r.Context(), update)
	switch {
	case errors.Is(err, repository.ErrTagConflict):
		writeErr(w, http.StatusConflict, "refresh items")
	case errors.Is(err, model.ErrTagUpdate):
		writeErr(w, http.StatusBadRequest, "invalid tag update")
	case err != nil:
		writeErr(w, http.StatusInternalServerError, "tag update failed")
	default:
		writeJSON(w, http.StatusOK, map[string][]model.ItemTags{"items": result})
	}
}

// Reject duplicates and alternate casing before decoding a mutation. All
// listed fields are required. No optional default may widen the selection.
func tagObject(raw []byte, fields map[string]any) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok || fields[key] == nil || d.Decode(fields[key]) != nil {
			return false
		}
		delete(fields, key)
	}
	tok, err := d.Token()
	return err == nil && tok == json.Delim('}') && len(fields) == 0 && d.Decode(new(json.RawMessage)) == io.EOF
}

// time.Parse alone silently truncates extra fractional digits.
var tagVersionTime = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}([.][0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)

func decodeTagUpdate(raw []byte) (model.TagUpdate, error) {
	var u model.TagUpdate
	var items []json.RawMessage
	if !tagObject(raw, map[string]any{"items": &items, "add": &u.Add, "remove": &u.Remove}) || len(items) > 128 {
		return u, model.ErrTagUpdate
	}
	for _, data := range items {
		var v model.TagVersion
		var stamp string
		if !tagObject(data, map[string]any{"id": &v.ID, "updated_at": &stamp}) || !tagVersionTime.MatchString(stamp) {
			return u, model.ErrTagUpdate
		}
		var err error
		v.UpdatedAt, err = time.Parse(time.RFC3339Nano, stamp)
		if err != nil {
			return u, model.ErrTagUpdate
		}
		u.Items = append(u.Items, v)
	}
	return u, u.Validate()
}
