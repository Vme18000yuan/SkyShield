package application

import (
	"context"
	"github.com/yyhuni/lunafox/server/internal/airuntime"
)

type Store interface {
	CreateProject(context.Context, int, CreateProject) (*Project, error)
	UpdateProjectScope(context.Context, int, string, UpdateProjectScope) (*Project, error)
	GetProject(context.Context, int, string, bool) (*Project, error)
	ListProjects(context.Context, int, int, int, int) ([]Project, int64, error)
	DeleteProject(context.Context, int, string) error
	Overview(context.Context, int, int, string) (Overview, error)
	Inventory(context.Context, int, string, int, int) (*Inventory, error)
	Hosts(context.Context, int, string, int, int) ([]Host, int64, error)
	Services(context.Context, int, string, int, int) ([]Service, int64, error)
	Findings(context.Context, int, string, int, int) ([]Finding, int64, error)
	Observations(context.Context, int, string, string, int, int) ([]Observation, int64, error)
	Observation(context.Context, int, string, string) (*Observation, error)
	CreateScan(context.Context, int, Project, CreateScan) (*Scan, error)
	Scans(context.Context, int, string, int, int) ([]Scan, int64, error)
	GetScan(context.Context, int, string, string) (*Scan, error)
	CancelScan(context.Context, int, string, string) (*Scan, error)
	CancelScans(context.Context, int, string) (int64, error)
	ExpireScans(context.Context) error
	ClaimScan(context.Context) (*Scan, *Project, error)
	RenewScan(context.Context, Scan, string) (bool, error)
	FinishScan(context.Context, Scan, ScanOutput, error) error
	CreateRun(context.Context, int, string, CreateRun) (*Run, error)
	Runs(context.Context, int, string) ([]Run, error)
	Conversations(context.Context, int, int64) ([]Conversation, error)
	Conversation(context.Context, int, int64) (*Conversation, error)
	DeleteConversation(context.Context, int, int64) error
	ExecutionProject(context.Context, airuntime.TaskExecution) (*Project, error)
	SaveReport(context.Context, airuntime.TaskExecution, string) error
}
type Scanner interface {
	Capabilities(context.Context, int) (Capabilities, error)
	Scan(context.Context, Project, Scan, func(string)) (ScanOutput, error)
}
