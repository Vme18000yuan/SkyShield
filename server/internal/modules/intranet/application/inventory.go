package application

import "time"

type InventorySource struct {
	ScanID     string    `json:"scanId"`
	FinishedAt time.Time `json:"finishedAt"`
}

type Inventory struct {
	Project      *Project
	Source       *InventorySource
	Hosts        []Host
	Services     []Service
	HostCount    int64
	ServiceCount int64
}
