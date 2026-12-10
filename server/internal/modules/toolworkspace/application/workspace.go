package application

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

const MaxDocumentBytes = 32 << 20

var (
	ErrInvalid   = errors.New("invalid tool workspace")
	ErrForbidden = errors.New("tool workspace access denied")
	ErrConflict  = errors.New("tool workspace changed")
	ErrTooLarge  = errors.New("tool workspace exceeds 32 MiB")
)

type Workspace struct {
	Name       string          `json:"name"`
	Revision   int64           `json:"revision"`
	MutationID string          `json:"mutationId"`
	Document   json.RawMessage `json:"document"`
	UpdatedAt  *time.Time      `json:"updatedAt"`
}

type Update struct {
	Revision   int64           `json:"revision"`
	MutationID string          `json:"mutationId"`
	Document   json.RawMessage `json:"document"`
}

type Service struct{ store Store }

func NewService(store Store) *Service { return &Service{store: store} }
func validScope(user int, kind string) bool {
	return user > 0 && (kind == "repeater" || kind == "notebook")
}

func (s *Service) Get(ctx context.Context, user int, kind string) (Workspace, error) {
	if !validScope(user, kind) {
		return Workspace{}, ErrInvalid
	}
	return s.store.Get(ctx, user, kind)
}

func (s *Service) Save(ctx context.Context, user int, kind string, update Update) (Workspace, error) {
	if len(update.Document) > MaxDocumentBytes {
		return Workspace{}, ErrTooLarge
	}
	id, err := uuid.Parse(update.MutationID)
	if !validScope(user, kind) || err != nil || id.String() != update.MutationID || update.Revision < 0 ||
		!utf8.Valid(update.Document) || !json.Valid(update.Document) {
		return Workspace{}, ErrInvalid
	}
	var envelope struct {
		Version int `json:"version"`
	}
	if json.Unmarshal(update.Document, &envelope) != nil || envelope.Version != 1 {
		return Workspace{}, ErrInvalid
	}
	var document bytes.Buffer
	if json.Compact(&document, update.Document) != nil {
		return Workspace{}, ErrInvalid
	}
	update.Document = document.Bytes()
	return s.store.Save(ctx, user, kind, update)
}
