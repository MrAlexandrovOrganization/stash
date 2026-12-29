//go:build integration

package service

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"stash/internal/model"
	"stash/internal/repository"
)

func TestItemTagsAtomicSelection(t *testing.T) {
	db, repo, _ := uploadFixture(t)
	ctx := t.Context()
	s := &svc{repo: repo}
	edit := model.TagUpdate{Add: []string{" #Летний   парк ", "Коты"}, Remove: []string{"Дом"}}
	var before []*model.Item
	legacy := strings.Repeat("x", 70)
	for i := range 129 {
		id := uuid.NewString()
		tags := []string{"#Дом", "Old,Name", legacy, "#коты"}
		if i%2 == 0 {
			tags = append(tags, "Вечер")
		}
		_, err := db.Exec(ctx, `INSERT INTO items(id,type,file_name,content_type,size,storage_path,description,tags,source,original_caption,updated_at)
        VALUES($1,'image','file.jpg','image/jpeg',1,$1,'Caption',$2,'telegram','Original','2026-02-17T01:02:03.123456Z')`, id, tags)
		if err != nil {
			t.Fatal(err)
		}
		item, err := repo.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		before = append(before, item)
		edit.Items = append(edit.Items, model.TagVersion{ID: id, UpdatedAt: item.UpdatedAt})
	}
	if _, err := s.UpdateTags(ctx, edit); !errors.Is(err, model.ErrTagUpdate) {
		t.Fatal(err)
	}
	edit.Items = edit.Items[:128]
	edit.Items[127].UpdatedAt = edit.Items[127].UpdatedAt.Add(-time.Nanosecond)
	if _, err := s.UpdateTags(ctx, edit); !errors.Is(err, repository.ErrTagConflict) {
		t.Fatal("stale", err)
	}
	edit.Items[127].UpdatedAt = before[127].UpdatedAt
	if item, err := repo.Get(ctx, before[0].ID); err != nil || !reflect.DeepEqual(item, before[0]) {
		t.Fatal("stale batch partly applied", item, err)
	}
	result, err := s.UpdateTags(ctx, edit)
	if err != nil || len(result) != 128 {
		t.Fatal("apply", len(result), err)
	}
	for i, b := range before {
		item, err := repo.Get(ctx, b.ID)
		if err != nil {
			t.Fatal(err)
		}
		want := *b
		if i < 128 {
			got := result[i]
			want.Tags = append(slices.Clone(b.Tags[1:]), "Летний парк")
			want.UpdatedAt = got.UpdatedAt
			if !got.UpdatedAt.After(b.UpdatedAt) || got.ID != b.ID || !slices.Equal(got.Tags, want.Tags) {
				t.Fatal(i, got)
			}
		}
		if !reflect.DeepEqual(item, &want) {
			t.Fatal("unrelated field changed", i, item, want)
		}
	}
	replay, err := s.UpdateTags(ctx, edit)
	if err != nil || !reflect.DeepEqual(replay, result) {
		t.Fatal("lost response replay changed timestamps", err)
	}
	future := edit
	future.Items = slices.Clone(edit.Items)
	future.Items[0].UpdatedAt = result[0].UpdatedAt.Add(time.Nanosecond)
	if _, err := s.UpdateTags(ctx, future); !errors.Is(err, repository.ErrTagConflict) {
		t.Fatal("future version accepted as replay", err)
	}
	partial := edit
	partial.Items = slices.Clone(edit.Items)
	partial.Items[127] = model.TagVersion{ID: before[128].ID, UpdatedAt: before[128].UpdatedAt}
	if _, err := s.UpdateTags(ctx, partial); !errors.Is(err, repository.ErrTagConflict) {
		t.Fatal("partial replay accepted", err)
	}
	if item, err := repo.Get(ctx, before[128].ID); err != nil || !reflect.DeepEqual(item, before[128]) {
		t.Fatal("mixed replay wrote remaining item", item, err)
	}
	partial.Items[127].ID = uuid.NewString()
	if _, err := s.UpdateTags(ctx, partial); !errors.Is(err, repository.ErrTagConflict) {
		t.Fatal("missing id", err)
	}
	for tag, n := range map[string]int{"#летний парк": 128, "Летний    парк": 128, "КоТы": 129, "Дом": 1, "летний": 0, "вечер": 65} {
		page, err := s.SearchPage(ctx, model.SearchQuery{Tags: []string{tag}, Limit: 1})
		if err != nil || page.Total != n || len(page.Items) != min(n, 1) {
			t.Fatal("tag search", tag, page, err)
		}
	}
	filtered, err := s.SearchPage(ctx, model.SearchQuery{Tags: []string{"#Коты"}, ExcludeTags: []string{"#Летний парк"}, Limit: 10})
	if err != nil || filtered.Total != 1 || filtered.Items[0].ID != before[128].ID {
		t.Fatal("case-insensitive negative filter", filtered, err)
	}
	for prefix, want := range map[string][]string{"ле": {"Летний парк"}, "": {"коты", "Летний парк", "Вечер", "Дом"}, "%": {}, "_": {}} {
		tags, err := s.TagSuggestions(ctx, prefix)
		if err != nil || !slices.Equal(tags, want) {
			t.Fatal("tags", prefix, tags, err)
		}
	}
}

func TestItemTagsConcurrent(t *testing.T) {
	db, repo, _ := uploadFixture(t)
	ctx := t.Context()
	var versions []model.TagVersion
	for range 2 {
		v := model.TagVersion{ID: uuid.NewString()}
		if err := db.QueryRow(ctx, `INSERT INTO items(id,type,file_name,content_type,size,storage_path) VALUES($1,'image','a.jpg','image/jpeg',1,$1) RETURNING updated_at`, v.ID).Scan(&v.UpdatedAt); err != nil {
			t.Fatal(err)
		}
		versions = append(versions, v)
	}
	ch := make(chan error, 2)
	for i := range 2 {
		v := slices.Clone(versions)
		if i == 1 {
			slices.Reverse(v)
		}
		go func() {
			_, err := repo.UpdateTags(ctx, model.TagUpdate{Items: v, Add: []string{fmt.Sprintf("Test %d", i)}, Remove: []string{}})
			ch <- err
		}()
	}
	a, b := <-ch, <-ch
	if (a == nil) == (b == nil) || !errors.Is(errors.Join(a, b), repository.ErrTagConflict) {
		t.Fatal(a, b)
	}
	one, err := repo.Get(ctx, versions[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	two, err := repo.Get(ctx, versions[1].ID)
	if err != nil || len(one.Tags) != 1 || !slices.Equal(one.Tags, two.Tags) {
		t.Fatal(one, two, err)
	}
	update := model.TagUpdate{Items: []model.TagVersion{{ID: one.ID, UpdatedAt: one.UpdatedAt}}, Add: []string{}, Remove: one.Tags}
	got, err := repo.UpdateTags(ctx, update)
	if err != nil || len(got) != 1 || got[0].Tags == nil || len(got[0].Tags) != 0 {
		t.Fatal(got, err)
	}
	update.Items[0].UpdatedAt = got[0].UpdatedAt
	for i := range 50 {
		update.Add = append(update.Add, fmt.Sprintf("Topic %02d", i))
	}
	if _, err := repo.UpdateTags(ctx, update); err != nil {
		t.Fatal(err)
	}
	tags, err := repo.TagSuggestions(ctx, "")
	if err != nil || len(tags) != 50 {
		t.Fatal(tags, err)
	}
}
