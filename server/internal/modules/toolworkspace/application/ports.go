package application

import "context"

type Store interface {
	Get(context.Context, int, string) (Workspace, error)
	Save(context.Context, int, string, Update) (Workspace, error)
}
