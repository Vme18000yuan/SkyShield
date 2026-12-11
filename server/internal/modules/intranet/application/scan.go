package application

import (
	"encoding/json"
	"time"
)

type Scan struct {
	InputFilename    string          `json:"inputFilename,omitempty"`
	InputDigest      string          `json:"-"`
	ID               string          `json:"id"`
	ProjectID        string          `json:"projectId"`
	TaskID           *int64          `json:"taskId,omitempty,string"`
	ExecutionID      string          `json:"-"`
	RequestID        string          `json:"requestId"`
	RequestHash      string          `json:"-"`
	Mode             string          `json:"mode"`
	Targets          json.RawMessage `json:"targets"`
	Ports            json.RawMessage `json:"ports"`
	Options          json.RawMessage `json:"options"`
	Status           string          `json:"status"`
	Phase            string          `json:"phase"`
	EngineVersion    string          `json:"engineVersion"`
	Diagnostic       string          `json:"diagnostic"`
	ObservationCount int64           `json:"observationCount"`
	FindingCount     int64           `json:"findingCount"`
	LeaseToken       string          `json:"-"`
	CreatedAt        time.Time       `json:"createdAt"`
	StartedAt        *time.Time      `json:"startedAt"`
	FinishedAt       *time.Time      `json:"finishedAt"`
}
type CreateScan struct {
	RequestID   string      `json:"requestId"`
	Mode        string      `json:"mode"`
	Targets     []string    `json:"targets"`
	Ports       []int       `json:"ports"`
	Options     ScanOptions `json:"options"`
	TaskID      *int64      `json:"-"`
	ExecutionID string      `json:"-"`
}
type Observation struct {
	ID         string          `json:"id"`
	ScanID     string          `json:"scanId"`
	IP         string          `json:"ip"`
	Port       int             `json:"port"`
	Kind       string          `json:"kind"`
	Status     string          `json:"status"`
	Details    json.RawMessage `json:"details"`
	ObservedAt time.Time       `json:"observedAt"`
}
type GraphNode struct {
	ID      string         `json:"id"`
	Label   string         `json:"label"`
	Kind    string         `json:"kind"`
	Details map[string]any `json:"details,omitempty"`
}
type GraphEdge struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Target string `json:"target"`
	Kind   string `json:"kind"`
	Label  string `json:"label"`
}
type TopologyGraph struct {
	InventorySource *InventorySource `json:"inventorySource,omitempty"`
	Nodes           []GraphNode      `json:"nodes"`
	Edges           []GraphEdge      `json:"edges"`
	Truncated       bool             `json:"truncated"`
	ObservedAt      time.Time        `json:"observedAt"`
}
type ScanOutput struct {
	Observations  []Observation
	Diagnostic    string
	EngineVersion string
	Incomplete    bool
}
type Capability struct {
	Ready    bool     `json:"ready"`
	Version  string   `json:"version"`
	Message  string   `json:"message"`
	Features []string `json:"features,omitempty"`
}
type Capabilities struct {
	Fscan    Capability `json:"fscan"`
	Impacket Capability `json:"impacket"`
	Netexec  Capability `json:"netexec"`
	Executor string     `json:"executor"`
}
type Run struct {
	ID        string    `json:"id"`
	ProjectID string    `json:"projectId"`
	TaskID    int64     `json:"taskId,string"`
	Status    string    `json:"status"`
	Goal      string    `json:"goal"`
	Report    string    `json:"report"`
	CreatedAt time.Time `json:"createdAt"`
}
type CreateRun struct {
	RequestID     string   `json:"requestId"`
	Goal          string   `json:"goal"`
	LLMProfileIDs []string `json:"llmProfileIds"`
	Conversation  bool     `json:"conversation,omitempty"`
}
type Conversation struct {
	ID           int64      `json:"id,string"`
	DisplayName  string     `json:"displayName"`
	LLMProfileID *string    `json:"llmProfileId"`
	PinnedAt     *time.Time `json:"pinnedAt"`
	Running      bool       `json:"running"`
	CreatedAt    time.Time  `json:"createdAt"`
	UpdatedAt    time.Time  `json:"updatedAt"`
}
