//go:build integration

package service

import (
	"github.com/jackc/pgx/v5/pgxpool"
	"testing"
)

// TelegramFixture exposes the existing disposable DB and fake object store
// to the external test package so it can also register the real HTTP handler.
func TelegramFixture(t *testing.T) (*pgxpool.Pool, Service) {
	db, repo, files := uploadFixture(t)
	return db, New(repo, files, nil, nil)
}
