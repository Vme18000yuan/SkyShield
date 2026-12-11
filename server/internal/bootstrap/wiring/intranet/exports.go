package intranetwiring

import (
	"context"
	"net"
	"os"
	"path/filepath"

	aiapp "github.com/yyhuni/lunafox/server/internal/modules/aiworkbench/application"
	airepo "github.com/yyhuni/lunafox/server/internal/modules/aiworkbench/repository"
	app "github.com/yyhuni/lunafox/server/internal/modules/intranet/application"
	infra "github.com/yyhuni/lunafox/server/internal/modules/intranet/infrastructure"
	repo "github.com/yyhuni/lunafox/server/internal/modules/intranet/repository"
	"gorm.io/gorm"
)

func NewIntranetStoreAdapter(db *gorm.DB) app.Store {
	return &repo.Store{DB: db, CreateTask: func(ctx context.Context, tx *gorm.DB, in aiapp.CreateTaskInput) (*aiapp.Task, error) {
		return aiapp.NewTaskFacade(airepo.NewTaskStore(tx), nil, nil).Create(ctx, in)
	}}
}
func NewIntranetScannerAdapter() app.Scanner {
	root := os.Getenv("SKYSHIELD_INTRANET_TOOLS_DIR")
	if root == "" {
		cwd, _ := os.Getwd()
		root = filepath.Join(cwd, ".local/intranet-tools")
		if filepath.Base(cwd) == "server" {
			root = filepath.Join(filepath.Dir(cwd), ".local/intranet-tools")
		}
	}
	root, _ = filepath.Abs(root)
	return &infra.Scanner{Root: root}
}
func NewIntranetApplicationService(db *gorm.DB) *app.Facade {
	return &app.Facade{Store: NewIntranetStoreAdapter(db), Scanner: NewIntranetScannerAdapter(), LookupNetIP: net.DefaultResolver.LookupNetIP}
}

var _ app.Store = (*repo.Store)(nil)
var _ app.Scanner = (*infra.Scanner)(nil)
