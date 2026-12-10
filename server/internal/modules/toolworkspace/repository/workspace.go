package repository

import (
	"context"
	"encoding/json"
	"time"

	assets "github.com/yyhuni/lunafox/server/internal/modules/assetregistry/application"
	app "github.com/yyhuni/lunafox/server/internal/modules/toolworkspace/application"
	"gorm.io/gorm"
)

type Store struct{ db *gorm.DB }

func NewStore(db *gorm.DB) *Store { return &Store{db: db} }

var _ app.Store = (*Store)(nil)

type savedWorkspace struct {
	Revision   int64
	MutationID string
	Document   string
	UpdatedAt  time.Time
}

func authorize(db *gorm.DB, user int) error {
	var allowed bool
	err := db.Raw(`SELECT EXISTS(SELECT 1 FROM tenant_membership m JOIN tenant t ON t.id=m.tenant_id JOIN auth_user u ON u.id=m.user_id WHERE m.tenant_id=? AND m.user_id=? AND t.status='active' AND u.is_active)`, assets.DefaultTenantID, user).Scan(&allowed).Error
	if err != nil {
		return err
	}
	if !allowed {
		return app.ErrForbidden
	}
	return nil
}

func read(db *gorm.DB, user int, kind string) (app.Workspace, error) {
	var row savedWorkspace
	err := db.Raw(`SELECT revision,mutation_id::text,document,updated_at FROM user_tool_workspace WHERE tenant_id=? AND owner_user_id=? AND kind=?`, assets.DefaultTenantID, user, kind).Scan(&row).Error
	out := app.Workspace{Document: json.RawMessage("null")}
	if row.Revision > 0 {
		out.Revision = row.Revision
		out.MutationID = row.MutationID
		out.Document = json.RawMessage(row.Document)
		out.UpdatedAt = &row.UpdatedAt
	}
	return out, err
}

func (s *Store) Get(ctx context.Context, user int, kind string) (app.Workspace, error) {
	db := s.db.WithContext(ctx)
	if err := authorize(db, user); err != nil {
		return app.Workspace{}, err
	}
	return read(db, user, kind)
}

func (s *Store) Save(ctx context.Context, user int, kind string, update app.Update) (app.Workspace, error) {
	var out app.Workspace
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Serialize create as well as update for this owner. The membership row
		// already exists, so concurrent first saves cannot bypass the revision.
		if err := tx.Exec(`SELECT 1 FROM tenant_membership WHERE tenant_id=? AND user_id=? FOR UPDATE`, assets.DefaultTenantID, user).Error; err != nil {
			return err
		}
		if err := authorize(tx, user); err != nil {
			return err
		}
		current, err := read(tx, user, kind)
		if err != nil {
			return err
		}
		if current.MutationID == update.MutationID && string(current.Document) == string(update.Document) {
			out = current
			return nil
		}
		if current.Revision != update.Revision || current.MutationID == update.MutationID {
			return app.ErrConflict
		}
		err = tx.Exec(`INSERT INTO user_tool_workspace(tenant_id,owner_user_id,kind,revision,mutation_id,document) VALUES(?,?,?,1,?,?) ON CONFLICT(tenant_id,owner_user_id,kind) DO UPDATE SET revision=user_tool_workspace.revision+1,mutation_id=EXCLUDED.mutation_id,document=EXCLUDED.document,updated_at=clock_timestamp()`, assets.DefaultTenantID, user, kind, update.MutationID, string(update.Document)).Error
		if err != nil {
			return err
		}
		out, err = read(tx, user, kind)
		return err
	})
	return out, err
}
