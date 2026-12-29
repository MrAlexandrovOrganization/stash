package service

import (
	"context"
	"stash/internal/model"
)

func (s *svc) TagSuggestions(ctx context.Context, prefix string) ([]string, error) {
	return s.repo.TagSuggestions(ctx, prefix)
}

func (s *svc) UpdateTags(ctx context.Context, u model.TagUpdate) ([]model.ItemTags, error) {
	return s.repo.UpdateTags(ctx, u)
}
