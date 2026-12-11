package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/yyhuni/lunafox/server/internal/auth"
	wiring "github.com/yyhuni/lunafox/server/internal/bootstrap/wiring/intranet"
	settingsrepo "github.com/yyhuni/lunafox/server/internal/modules/aisettings/repository"
	app "github.com/yyhuni/lunafox/server/internal/modules/intranet/application"
	"github.com/yyhuni/lunafox/server/internal/modules/intranet/handler"
	"github.com/yyhuni/lunafox/server/internal/modules/intranet/router"
)

func TestIntranetRetirementPostgres(t *testing.T) {
	db, _ := openIntranetTestDB(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var owner, org int
	must(db.Raw(`INSERT INTO auth_user(username,password) VALUES(?,'unused') RETURNING id`, uuid.NewString()).Row().Scan(&owner))
	must(db.Raw(`INSERT INTO organization(name) VALUES(?) RETURNING id`, uuid.NewString()).Row().Scan(&org))
	store := wiring.NewIntranetStoreAdapter(db)
	f := &app.Facade{Store: store, Scanner: intranetTestScanner{}}
	p, err := f.CreateProject(ctx, owner, app.CreateProject{DisplayName: "历史目录项目", OrganizationID: org, CIDRs: []string{"192.0.2.1"}, Ports: []int{80}})
	must(err)
	t.Cleanup(func() {
		db.Exec(`UPDATE intranet_scan SET status='cancelled',lease_token=NULL,lease_until=NULL WHERE project_id=? AND status IN ('queued','running','cancelling')`, p.ID)
	})
	const tenant = "00000000-0000-0000-0000-000000000001"
	managed, native, custom := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for id, command := range map[string]string{
		managed: "/opt/skyshield/intranet-tools/sources/bloodhound_mcp/.venv/bin/python",
		native:  "/srv/skyshield/.local/intranet-tools/bloodhound-mcp",
		custom:  "/srv/custom/python",
	} {
		// A custom server with the old display name stays enabled; renamed
		// installed adapters still retire based on their executable paths.
		name := id
		if id == custom {
			name = "BloodHound-CE"
		}
		must(db.Exec(`INSERT INTO ai_mcp_server(id,tenant_id,name,transport,endpoint,command,enabled,created_by,encrypted_env)
		 VALUES(?,?,?,'stdio','',?,true,?,?)`, id, tenant, name, command, owner, []byte("fixture-secret")).Error)
		must(db.Exec(`INSERT INTO ai_mcp_server_agent(tenant_id,server_id,agent_key) VALUES(?,?,'internal_pentest')`, tenant, id).Error)
	}
	must(db.Exec(`UPDATE intranet_project SET bloodhound_mcp_id=?,domain_sid='S-1-5-21-1-2-3' WHERE id=?`, managed, p.ID).Error)
	// This helper refuses production database names. Recreate pre-upgrade rows
	// only inside its isolated PostgreSQL instance.
	down, err := migrationsFS.ReadFile("migrations/000118_retire_bloodhound.down.sql")
	must(err)
	up, err := migrationsFS.ReadFile("migrations/000118_retire_bloodhound.up.sql")
	must(err)
	must(db.Exec(string(down)).Error)
	completed := uuid.NewString()
	for _, status := range []string{"queued", "running", "cancelling", "succeeded"} {
		id := uuid.NewString()
		if status == "succeeded" {
			id = completed
		}
		must(db.Exec(`INSERT INTO intranet_scan(id,project_id,request_id,request_hash,mode,targets,ports,status,diagnostic,input_payload,input_filename,input_digest,lease_token,lease_until)
		 VALUES(?,?,?,'fixture','bloodhound','[]','[]',?,'历史诊断',?,'fixture.json','fixture',?::uuid,clock_timestamp()+interval '1 hour')`, id, p.ID, uuid.NewString(), status, []byte("fixture-upload"), uuid.NewString()).Error)
	}
	const graph = `{"nodes":[{"id":"historic-object"}],"edges":[]}`
	must(db.Exec(`INSERT INTO intranet_directory_snapshot(project_id,scan_id,domain_sid,graph) VALUES(?,?,'S-1-5-21-1-2-3',?::jsonb)`, p.ID, completed, graph).Error)
	network, err := f.CreateScan(ctx, owner, p.ID, app.CreateScan{RequestID: uuid.NewString(), Mode: "discovery"})
	// Four historical fixture rows exceed the normal enqueue limit, so enqueue
	// after migration instead of bypassing the production queue contract.
	if !errors.Is(err, app.ErrBusy) {
		t.Fatalf("fixture queue limit: %v", err)
	}
	must(db.Exec(string(up)).Error)
	var active, cancelled, preserved int64
	must(db.Raw(`SELECT count(*) FROM intranet_scan WHERE project_id=? AND mode='bloodhound' AND status IN ('queued','running','cancelling')`, p.ID).Scan(&active).Error)
	must(db.Raw(`SELECT count(*) FROM intranet_scan WHERE project_id=? AND mode='bloodhound' AND status='cancelled' AND lease_token IS NULL AND lease_until IS NULL AND finished_at IS NOT NULL`, p.ID).Scan(&cancelled).Error)
	must(db.Raw(`SELECT count(*) FROM intranet_scan WHERE project_id=? AND input_payload=? AND diagnostic LIKE '历史诊断%'`, p.ID, []byte("fixture-upload")).Scan(&preserved).Error)
	if active != 0 || cancelled != 3 || preserved != 4 {
		t.Fatalf("retirement lost state: active=%d cancelled=%d preserved=%d", active, cancelled, preserved)
	}
	for _, id := range []string{managed, native, custom} {
		var row struct {
			Enabled  bool
			Secret   []byte
			Bindings int64
		}
		must(db.Raw(`SELECT enabled,encrypted_env AS secret,(SELECT count(*) FROM ai_mcp_server_agent WHERE server_id=s.id) AS bindings FROM ai_mcp_server s WHERE id=?`, id).Scan(&row).Error)
		if row.Enabled != (id == custom) || string(row.Secret) != "fixture-secret" || (id == custom && row.Bindings != 1) || (id != custom && row.Bindings != 0) {
			t.Fatalf("incorrect connection retirement: %s %+v", id, row)
		}
	}
	current, err := store.GetProject(ctx, owner, p.ID, false)
	must(err)
	previous, settings := current.Settings(), app.ProjectSettings{Description: "仍可编辑备注"}
	_, err = f.UpdateProjectScope(ctx, owner, p.ID, app.UpdateProjectScope{Previous: current.Scope(), ProjectScope: current.Scope(), PreviousSettings: &previous, Settings: &settings})
	must(err)
	var history int64
	must(db.Raw(`SELECT count(*) FROM intranet_project p JOIN intranet_directory_snapshot d ON d.project_id=p.id JOIN intranet_scan s ON s.id=d.scan_id
	 WHERE p.id=? AND p.bloodhound_mcp_id=? AND p.domain_sid=d.domain_sid AND d.graph=?::jsonb AND s.status='succeeded' AND s.diagnostic='历史诊断'`, p.ID, managed, graph).Scan(&history).Error)
	if history != 1 {
		t.Fatal("historical binding, graph or completed scan was changed")
	}
	for _, create := range []func() error{
		func() error {
			_, e := f.CreateScan(ctx, owner, p.ID, app.CreateScan{RequestID: uuid.NewString(), Mode: "bloodhound"})
			return e
		},
		func() error {
			_, e := store.CreateScan(ctx, owner, *current, app.CreateScan{RequestID: uuid.NewString(), Mode: "bloodhound"})
			return e
		},
	} {
		if !errors.Is(create(), app.ErrInvalid) {
			t.Fatal("retired scan mode accepted")
		}
	}
	if err := db.Exec(`UPDATE intranet_scan SET status='queued' WHERE id=?`, completed).Error; err == nil {
		t.Fatal("database accepted revived directory work")
	}
	network, err = f.CreateScan(ctx, owner, p.ID, app.CreateScan{RequestID: uuid.NewString(), Mode: "discovery"})
	must(err)
	claimed, _, err := store.ClaimScan(ctx)
	must(err)
	if claimed == nil || claimed.ID != network.ID {
		t.Fatal("network work blocked by historical directory scans")
	}
	must(store.FinishScan(ctx, *claimed, app.ScanOutput{}, nil))
	engine := gin.New()
	router.RegisterIntranetRoutes(engine.Group("/v1", func(c *gin.Context) { c.Set("userClaims", &auth.Claims{UserID: owner}) }), &handler.Handler{App: f})
	for _, route := range []string{"bloodhound", "directory"} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			res := httptest.NewRecorder()
			engine.ServeHTTP(res, httptest.NewRequest(method, "/v1/intranetProjects/"+p.ID+"/"+route, nil))
			if res.Code != http.StatusNotFound {
				t.Fatalf("retired route still served: %s %s %d", method, route, res.Code)
			}
		}
	}
	raw, err := json.Marshal(current)
	must(err)
	if strings.Contains(string(raw), "bloodhound") || strings.Contains(string(raw), "domainSid") {
		t.Fatal("project exposes retired configuration")
	}

	// Disabled rows remain visible in MCP settings. The follow-up migration
	// removes the installed adapters, including one renamed by an administrator.
	cleanup, err := migrationsFS.ReadFile("migrations/000119_remove_retired_bloodhound_mcp.up.sql")
	must(err)
	for range 2 {
		must(db.Exec(string(cleanup)).Error)
	}
	must(db.Exec(`UPDATE tenant_membership SET role='admin' WHERE tenant_id=? AND user_id=?`, tenant, owner).Error)
	must(db.Exec(`UPDATE auth_user SET is_superuser=true WHERE id=?`, owner).Error)
	connections, err := settingsrepo.NewMCPStore(db).ListMCP(ctx, owner)
	must(err)
	customFound := false
	for _, connection := range connections {
		if connection.ID == managed || connection.ID == native {
			t.Fatal("retired connection remains visible in MCP settings")
		}
		if connection.ID == custom {
			customFound = connection.Enabled && connection.Name == "BloodHound-CE"
		}
	}
	if !customFound {
		t.Fatal("user-managed connection was removed based on its display name")
	}
	must(db.Raw(`SELECT count(*) FROM intranet_project p JOIN intranet_directory_snapshot d ON d.project_id=p.id JOIN intranet_scan s ON s.id=d.scan_id
	 WHERE p.id=? AND p.bloodhound_mcp_id IS NULL AND p.domain_sid=d.domain_sid AND d.graph=?::jsonb AND s.status='succeeded' AND s.diagnostic='历史诊断'`, p.ID, graph).Scan(&history).Error)
	if history != 1 {
		t.Fatal("removing the retired connection changed project or directory history")
	}
	var customIntact int64
	must(db.Raw(`SELECT count(*) FROM ai_mcp_server s JOIN ai_mcp_server_agent a ON a.server_id=s.id
	 WHERE s.id=? AND s.enabled AND s.encrypted_env=? AND a.agent_key='internal_pentest'`, custom, []byte("fixture-secret")).Scan(&customIntact).Error)
	if customIntact != 1 {
		t.Fatal("custom MCP configuration or Agent mapping changed")
	}
}
