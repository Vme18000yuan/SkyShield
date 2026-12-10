package repository

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	assets "github.com/yyhuni/lunafox/server/internal/modules/assetregistry/application"
	app "github.com/yyhuni/lunafox/server/internal/modules/toolworkspace/application"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestPersonalWorkspacesOnIsolatedPostgres(t *testing.T) {
	dsn := os.Getenv("SKYSHIELD_WORKSPACE_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated PostgreSQL DSN not configured")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal("cannot connect to isolated database")
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var name string
	if err = db.Raw(`SELECT current_database()`).Scan(&name).Error; err != nil || !strings.HasPrefix(name, "skyshield_workspace_test_") {
		t.Fatal("refusing non-test database")
	}
	for _, sql := range []string{
		`CREATE TABLE tenant(id UUID PRIMARY KEY,status TEXT NOT NULL)`,
		`CREATE TABLE auth_user(id INTEGER PRIMARY KEY,is_active BOOLEAN NOT NULL)`,
		`CREATE TABLE tenant_membership(tenant_id UUID NOT NULL,user_id INTEGER NOT NULL,PRIMARY KEY(tenant_id,user_id))`,
		`INSERT INTO auth_user VALUES(7,true),(8,true),(9,false),(10,true)`,
	} {
		if err = db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err = db.Exec(`INSERT INTO tenant VALUES(?,'active')`, assets.DefaultTenantID).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Exec(`INSERT INTO tenant_membership VALUES(?,7),(?,8),(?,9)`, assets.DefaultTenantID, assets.DefaultTenantID, assets.DefaultTenantID).Error; err != nil {
		t.Fatal(err)
	}
	migration, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "cmd", "server", "migrations", "000115_personal_tool_workspaces.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Exec(string(migration)).Error; err != nil {
		t.Fatal(err)
	}
	service := app.NewService(NewStore(db))
	ctx := context.Background()
	input := app.Update{MutationID: uuid.NewString(), Document: json.RawMessage(`{"version":1,"text":"GET /draft HTTP/1.1\r\nHost: example.test\r\n\r\n中文\u0000"}`)}
	saved, err := service.Save(ctx, 7, "repeater", input)
	if err != nil || saved.Revision != 1 || string(saved.Document) != string(input.Document) {
		t.Fatalf("first save: revision=%d err=%v", saved.Revision, err)
	}
	repeated, err := service.Save(ctx, 7, "repeater", input)
	if err != nil || repeated.Revision != 1 {
		t.Fatal("retry was not idempotent", err)
	}
	other, err := service.Get(ctx, 8, "repeater")
	if err != nil || other.Revision != 0 || string(other.Document) != "null" {
		t.Fatal("workspace leaked to another account")
	}
	other, err = service.Get(ctx, 7, "notebook")
	if err != nil || other.Revision != 0 {
		t.Fatal("repeater leaked into notebook")
	}
	for _, user := range []int{9, 10} {
		if _, err := service.Get(ctx, user, "repeater"); !errors.Is(err, app.ErrForbidden) {
			t.Fatalf("inactive/nonmember user %d accepted", user)
		}
	}
	stale := input
	stale.MutationID = uuid.NewString()
	if _, err = service.Save(ctx, 7, "repeater", stale); !errors.Is(err, app.ErrConflict) {
		t.Fatal("stale write accepted", err)
	}
	changed := input
	changed.Document = json.RawMessage(`{"version":1,"text":"different"}`)
	if _, err = service.Save(ctx, 7, "repeater", changed); !errors.Is(err, app.ErrConflict) {
		t.Fatal("mutation id reused with another document", err)
	}
	// Two first saves also compete on revision 0; exactly one can commit.
	var group sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		group.Add(1)
		go func() {
			defer group.Done()
			_, err := service.Save(ctx, 8, "notebook", app.Update{MutationID: uuid.NewString(), Document: json.RawMessage(`{"version":1,"notes":[]}`)})
			results <- err
		}()
	}
	group.Wait()
	close(results)
	success, conflict := 0, 0
	for err := range results {
		if err == nil {
			success++
		} else if errors.Is(err, app.ErrConflict) {
			conflict++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatalf("concurrent creates: success=%d conflict=%d", success, conflict)
	}
	deleted := app.Update{Revision: 1, MutationID: uuid.NewString(), Document: json.RawMessage(`{"version":1,"notes":[],"activeId":null}`)}
	if _, err = service.Save(ctx, 8, "notebook", deleted); err != nil {
		t.Fatal(err)
	}
	reloaded, err := service.Get(ctx, 8, "notebook")
	if err != nil || string(reloaded.Document) != string(deleted.Document) {
		t.Fatal("explicit deletion did not persist")
	}
}
