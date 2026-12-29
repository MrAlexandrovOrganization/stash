package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"stash/internal/model"
	"stash/internal/repository"
	"stash/internal/service"
)

type tagService struct {
	service.Service
	calls    int
	prefix   string
	conflict bool
}

func (s *tagService) TagSuggestions(_ context.Context, prefix string) ([]string, error) {
	s.calls++
	s.prefix = prefix
	return nil, nil
}

func (s *tagService) UpdateTags(_ context.Context, u model.TagUpdate) ([]model.ItemTags, error) {
	s.calls++
	if s.conflict {
		return nil, repository.ErrTagConflict
	}
	return []model.ItemTags{{TagVersion: u.Items[0], Tags: u.Apply([]string{"#Старый", "old,tag"})}}, nil
}

func TestItemTagsHTTP(t *testing.T) {
	svc := &tagService{}
	mux := http.NewServeMux()
	New(svc).Register(mux)
	call := func(path, body string, want int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/items/tags"+path, strings.NewReader(body)))
		if w.Code != want || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("status %d, want %d for %.160s", w.Code, want, body)
		}
		return w.Body.String()
	}
	const stamp = "2026-04-04T15:00:00.123456789+03:00"
	item := fmt.Sprintf(`{"id":%q,"updated_at":%q}`, timelineID, stamp)
	body := `{"items":[` + item + `],"add":["#Летний   парк"],"remove":["Старый"]}`
	for _, q := range []string{"?q=%00", "?q=x&q=y", "?q=%ff", "?other=x", "?q=x,y", "?q=%23%23x", "?q=" + strings.Repeat("x", 49)} {
		call(q, "", 400)
	}
	invalid := []string{
		"null", "{}", body + "{}", strings.Repeat(" ", 64<<10) + body,
		strings.Replace(body, item, item+","+item, 1),
		strings.Replace(body, item, "", 1),
		strings.Replace(body, timelineID, "bad", 1),
		strings.Replace(body, timelineID, "00000000-0000-0000-0000-000000000000", 1),
		strings.Replace(body, "updated_at", "Updated_At", 1),
		strings.Replace(body, `"id":`, `"id":null,"id":`, 1),
		strings.Replace(body, `"add":`, `"unknown":false,"add":`, 1),
		strings.Replace(body, `"add":`, `"add":[],"add":`, 1),
		strings.Replace(body, `["Старый"]`, `["#ЛЕТНИЙ парк"]`, 1),
		strings.Replace(body, `["Старый"]`, `["é","e\u0301"]`, 1),
		strings.Replace(body, `["Старый"]`, `[null]`, 1),
		strings.Replace(body, `["Старый"]`, `null`, 1),
		strings.Replace(body, `,"remove":["Старый"]`, "", 1),
		strings.Replace(body, "Старый", "a,b", 1),
		strings.Replace(body, "Старый", "#", 1),
		strings.Replace(body, "Старый", strings.Repeat("я", 49), 1),
		`{"items":[` + item + `],"add":[],"remove":[]}`,
	}
	for _, bad := range []string{"", "wrong", "2026-01-01", "2026-01-01T04:05:06.1234567891Z", "2026-01-01T04:05:06+24:00"} {
		invalid = append(invalid, strings.Replace(body, stamp, bad, 1))
	}
	var tooMany []string
	for i := range 51 {
		tooMany = append(tooMany, fmt.Sprintf("Tag%d", i))
	}
	encoded, err := json.Marshal(tooMany)
	if err != nil {
		t.Fatal(err)
	}
	invalid = append(invalid, strings.Replace(body, `["Старый"]`, string(encoded), 1), strings.Replace(body, `["#Летний   парк"]`, string(encoded), 1))
	for _, bad := range invalid {
		call("/update", bad, 400)
	}
	call("/update?force=true", body, 400)
	if svc.calls != 0 {
		t.Fatal("invalid request reached service")
	}
	for path, prefix := range map[string]string{"": "", "?q=": "", "?q=%23": "", "?q=%23Ле": "ле"} {
		if got := call(path, "", 200); strings.TrimSpace(got) != `{"tags":[]}` || svc.prefix != prefix {
			t.Fatal(got, svc.prefix)
		}
	}
	var result struct {
		Items []model.ItemTags `json:"items"`
	}
	raw := call("/update", body, 200)
	if json.Unmarshal([]byte(raw), &result) != nil || len(result.Items) != 1 {
		t.Fatal(raw)
	}
	got := result.Items[0]
	if got.ID != timelineID || got.UpdatedAt.Format(time.RFC3339Nano) != stamp || !slices.Equal(got.Tags, []string{"old,tag", "Летний парк"}) {
		t.Fatal(got)
	}
	svc.conflict = true
	if msg := call("/update", body, 409); strings.Contains(msg, timelineID) || strings.Contains(msg, "Старый") {
		t.Fatal("private payload in error")
	}
}

func TestItemTagsMultiwordFilter(t *testing.T) {
	svc := &pageService{}
	mux := http.NewServeMux()
	New(svc).Register(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/items/page?tags=Летний%20парк,%23Река", nil))
	if w.Code != 200 || !slices.Equal(svc.query.Tags, []string{"Летний парк", "#Река"}) || svc.query.Text != "" {
		t.Fatal(w.Code, svc.query)
	}
}
