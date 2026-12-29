package model

import (
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/text/unicode/norm"
)

var ErrTagUpdate = errors.New("invalid tag update")

type TagVersion struct {
	ID        string    `json:"id"`
	UpdatedAt time.Time `json:"updated_at"`
}

type TagUpdate struct {
	Items  []TagVersion `json:"items"`
	Add    []string     `json:"add"`
	Remove []string     `json:"remove"`
}

type ItemTags struct {
	TagVersion
	Tags []string `json:"tags"`
}

// ParseTag applies only to topic edits. Existing Stash clients can have
// stored arbitrary strings. An unrelated edit must preserve them verbatim.
func ParseTag(raw string) (label, key string, ok bool) {
	if !utf8.ValidString(raw) || strings.ContainsRune(raw, utf8.RuneError) || strings.ContainsFunc(raw, unicode.IsControl) || strings.Contains(raw, ",") {
		return "", "", false
	}
	raw = strings.TrimPrefix(strings.TrimSpace(raw), "#")
	label = norm.NFC.String(strings.Join(strings.Fields(raw), " "))
	key = norm.NFC.String(strings.ToLower(label))
	if label == "" || strings.HasPrefix(label, "#") || utf8.RuneCountInString(label) > 48 || utf8.RuneCountInString(key) > 48 {
		return "", "", false
	}
	return label, key, true
}

func TagPrefix(raw string) (string, error) {
	if !strings.ContainsFunc(raw, unicode.IsControl) && (strings.TrimSpace(raw) == "" || strings.TrimSpace(raw) == "#") {
		return "", nil
	}
	_, key, ok := ParseTag(raw)
	if !ok {
		return "", ErrTagUpdate
	}
	return key, nil
}

func (u TagUpdate) Validate() error {
	if len(u.Items) < 1 || len(u.Items) > 128 || u.Add == nil || u.Remove == nil || len(u.Add) > 50 || len(u.Remove) > 50 || len(u.Add)+len(u.Remove) == 0 {
		return ErrTagUpdate
	}
	ids := make(map[string]bool, len(u.Items))
	for _, v := range u.Items {
		id, err := uuid.Parse(v.ID)
		if err != nil || id == uuid.Nil || id.String() != v.ID || ids[v.ID] || v.UpdatedAt.IsZero() {
			return ErrTagUpdate
		}
		ids[v.ID] = true
	}
	seen := map[string]bool{}
	for _, list := range [][]string{u.Add, u.Remove} {
		for _, raw := range list {
			_, key, ok := ParseTag(raw)
			if !ok || seen[key] {
				return ErrTagUpdate
			}
			seen[key] = true
		}
	}
	return nil
}

// Apply preserves the order and spelling of retained tags and appends only
// new ones, in request order. Invalid historical tags cannot be targeted.
func (u TagUpdate) Apply(tags []string) []string {
	drop := map[string]bool{}
	for _, raw := range u.Remove {
		_, key, _ := ParseTag(raw)
		drop[key] = true
	}
	result := make([]string, 0, len(tags)+len(u.Add))
	seen := map[string]bool{}
	for _, raw := range tags {
		_, key, ok := ParseTag(raw)
		if ok && drop[key] {
			continue
		}
		result = append(result, raw)
		seen[key] = true
	}
	for _, raw := range u.Add {
		label, key, _ := ParseTag(raw)
		if !seen[key] {
			result = append(result, label)
		}
	}
	return result
}
