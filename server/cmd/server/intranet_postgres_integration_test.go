package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	artexdb "github.com/Autumn-27/artex/db"
	"github.com/google/uuid"
	"github.com/yyhuni/lunafox/server/internal/airuntime"
	wiring "github.com/yyhuni/lunafox/server/internal/bootstrap/wiring/intranet"
	serverdatabase "github.com/yyhuni/lunafox/server/internal/database"
	airepo "github.com/yyhuni/lunafox/server/internal/modules/aiworkbench/repository"
	app "github.com/yyhuni/lunafox/server/internal/modules/intranet/application"
	infra "github.com/yyhuni/lunafox/server/internal/modules/intranet/infrastructure"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

type intranetTestScanner struct{}

func (s intranetTestScanner) Capabilities(context.Context, int) (app.Capabilities, error) {
	return app.Capabilities{Fscan: app.Capability{Ready: true, Features: []string{"service_selection", "brute_force", "web_poc", "redis_file_write"}}, Impacket: app.Capability{Ready: true}, Netexec: app.Capability{Ready: true}}, nil
}
func (intranetTestScanner) Scan(context.Context, app.Project, app.Scan, func(string)) (app.ScanOutput, error) {
	return app.ScanOutput{}, nil
}
func openIntranetTestDB(t *testing.T) (*gorm.DB, string) {
	t.Helper()
	dsn := os.Getenv("SKYSHIELD_INTRANET_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated intranet PostgreSQL not configured")
	}
	db, e := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if e != nil {
		t.Fatal(e)
	}
	sqlDB, e := db.DB()
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	var dbName string
	if e = sqlDB.QueryRow("SELECT current_database()").Scan(&dbName); e != nil || !strings.HasPrefix(dbName, "skyshield_intranet_test_") {
		t.Fatal("requires isolated intranet test database", e)
	}
	oldFS, oldPath := serverdatabase.MigrationsFS, serverdatabase.MigrationsPath
	t.Cleanup(func() { serverdatabase.MigrationsFS, serverdatabase.MigrationsPath = oldFS, oldPath })
	serverdatabase.MigrationsFS, serverdatabase.MigrationsPath = migrationsFS, "migrations"
	if err := serverdatabase.RunMigrations(sqlDB); err != nil {
		t.Fatal(err)
	}
	if err := serverdatabase.RunMigrations(sqlDB); err != nil {
		t.Fatal(err)
	}
	return db, dsn
}

func TestIntranetWorkbenchPostgres(t *testing.T) {
	db, dsn := openIntranetTestDB(t)
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	ctx := context.Background()
	store := wiring.NewIntranetStoreAdapter(db)
	f := &app.Facade{Store: store, Scanner: intranetTestScanner{}}
	var user, other, org, org2 int
	must(db.Raw(`INSERT INTO auth_user(username,password) VALUES(?,'unused') RETURNING id`, uuid.NewString()).Row().Scan(&user))
	must(db.Raw(`INSERT INTO auth_user(username,password) VALUES(?,'unused') RETURNING id`, uuid.NewString()).Row().Scan(&other))
	must(db.Raw(`INSERT INTO organization(name) VALUES(?) RETURNING id`, uuid.NewString()).Row().Scan(&org))
	must(db.Raw(`INSERT INTO organization(name) VALUES(?) RETURNING id`, uuid.NewString()).Row().Scan(&org2))
	p, e := f.CreateProject(ctx, user, app.CreateProject{DisplayName: "测试内网", OrganizationID: org, CIDRs: []string{"10.20.30.1"}, Ports: []int{6379}})
	must(e)
	p2, e := f.CreateProject(ctx, user, app.CreateProject{DisplayName: "另一组织内网", OrganizationID: org2, CIDRs: []string{"10.20.30.1"}, Ports: []int{6379}})
	must(e)
	if _, e = store.GetProject(ctx, other, p.ID, false); !errors.Is(e, app.ErrNotFound) {
		t.Fatal("cross-owner project visible", e)
	}
	if _, e = f.CreateScan(ctx, user, p.ID, app.CreateScan{RequestID: uuid.NewString(), Mode: "discovery", Targets: []string{"10.20.30.2"}}); !errors.Is(e, app.ErrInvalid) {
		t.Fatal("out-of-scope target accepted", e)
	}
	in := app.CreateScan{RequestID: uuid.NewString(), Mode: "assessment", Options: app.ScanOptions{Services: []string{"redis"}, BruteForce: true, Reason: "验证 fixture 弱口令"}}
	scan, e := f.CreateScan(ctx, user, p.ID, in)
	must(e)
	repeat, e := f.CreateScan(ctx, user, p.ID, in)
	must(e)
	if repeat.ID != scan.ID {
		t.Fatal("scan replay duplicated work")
	}
	changed := in
	changed.Options.BruteForce = false
	if _, e = f.CreateScan(ctx, user, p.ID, changed); !errors.Is(e, app.ErrConflict) {
		t.Fatal("same request changed capability without conflict", e)
	}
	if e = store.DeleteProject(ctx, user, p.ID); !errors.Is(e, app.ErrBusy) {
		t.Fatal("queued project deleted", e)
	}
	claimed, _, e := store.ClaimScan(ctx)
	must(e)
	if claimed == nil || claimed.ID != scan.ID {
		t.Fatal("scan not claimable")
	}
	var persisted app.ScanOptions
	must(json.Unmarshal(claimed.Options, &persisted))
	if !persisted.BruteForce || persisted.WebPOC || persisted.RedisExploit != nil || len(persisted.Services) != 1 || persisted.Services[0] != "redis" {
		t.Fatal("claimed scan lost immutable capability selection")
	}
	output := app.ScanOutput{EngineVersion: "fixture", Observations: []app.Observation{{IP: "10.20.30.1", Port: 6379, Kind: "VULN", Status: "Unauthenticated access verified in fixture", Details: json.RawMessage(`{"service":"redis","vulnerability":"未授权访问","severity":"high"}`)}}}
	must(store.FinishScan(ctx, *claimed, output, nil))
	done, e := store.GetScan(ctx, user, p.ID, scan.ID)
	must(e)
	if done.Status != "succeeded" || done.ObservationCount != 1 {
		t.Fatalf("missing persisted result %+v", done)
	}
	findings, total, e := store.Findings(ctx, user, p.ID, 1, 20)
	must(e)
	if total != 1 || findings[0].VulnerabilityID == nil {
		t.Fatalf("risk not projected %+v", findings)
	}
	var riskOrg int
	must(db.Raw(`SELECT organization_id FROM vulnerability WHERE id=?`, *findings[0].VulnerabilityID).Row().Scan(&riskOrg))
	if riskOrg != org {
		t.Fatal("wrong risk organization")
	}
	hosts, _, e := store.Hosts(ctx, user, p.ID, 1, 20)
	must(e)
	_, e = f.CreateScan(ctx, user, p2.ID, app.CreateScan{RequestID: uuid.NewString(), Mode: "assessment"})
	must(e)
	claimed, _, e = store.ClaimScan(ctx)
	must(e)
	must(store.FinishScan(ctx, *claimed, output, nil))
	otherHosts, _, e := store.Hosts(ctx, user, p2.ID, 1, 20)
	must(e)
	if len(hosts) != 1 || len(otherHosts) != 1 || hosts[0].AssetID == otherHosts[0].AssetID {
		t.Fatal("private IP identity leaked between organizations")
	}
	summary, e := store.Overview(ctx, user, org, "")
	must(e)
	if summary.ProjectCount != 1 || summary.HostCount != 1 || summary.High != 1 {
		t.Fatalf("wrong overview %+v", summary)
	}
	graph, e := f.Topology(ctx, user, p.ID)
	must(e)
	if len(graph.Nodes) != 5 || len(graph.Edges) != 4 {
		t.Fatalf("wrong logical topology %+v", graph)
	}
	run, e := f.CreateRun(ctx, user, p.ID, app.CreateRun{RequestID: uuid.NewString(), Goal: "复核已采集证据"})
	must(e)
	if _, e = store.Conversation(ctx, user, run.TaskID); !errors.Is(e, app.ErrNotFound) {
		t.Fatal("background assessment exposed as a conversation", e)
	}
	chatInput := app.CreateRun{RequestID: uuid.NewString(), Goal: "交互评估", Conversation: true}
	chat, e := f.CreateRun(ctx, user, p.ID, chatInput)
	must(e)
	if _, e = store.Conversation(ctx, other, chat.TaskID); !errors.Is(e, app.ErrNotFound) {
		t.Fatal("foreign conversation exposed", e)
	}
	rows, e := store.Conversations(ctx, user, 0)
	must(e)
	if len(rows) != 1 || rows[0].ID != chat.TaskID {
		t.Fatal("conversation list did not separate task and chat entries", rows)
	}
	chatInput.Conversation = false
	if _, e = f.CreateRun(ctx, user, p.ID, chatInput); !errors.Is(e, app.ErrConflict) {
		t.Fatal("retry changed the creation entry point", e)
	}
	tasks := airepo.NewTaskStore(db)
	_, e = tasks.ControlTask(ctx, user, run.TaskID, "start", false)
	must(e)
	task, e := tasks.ClaimTask(ctx, uuid.NewString())
	must(e)
	task, e = tasks.StampTaskStart(ctx, task)
	must(e)
	execution := airuntime.TaskExecution{ID: task.ID, ExplorationID: task.ExplorationID, TenantID: task.TenantID, UserID: user, RunID: task.ActiveRun, WorkbenchKind: app.Kind}
	policy, e := infra.Resolver(f)(ctx, execution)
	must(e)
	if policy == nil {
		t.Fatal("missing intranet policy")
	}
	// Exercise the real AI tool boundary and execution binding without an LLM or
	// a network scan. A duplicate call must return the same queued job.
	for _, tool := range policy.TransformTools(ctx, "", nil) {
		if tool.Name() != "network_scan" {
			continue
		}
		body := json.RawMessage(`{"mode":"assessment","targets":["10.20.30.1"],"ports":[6379],"options":{"services":["redis"],"redisExploit":{"writePath":"/tmp/skyshield-fixture.rdb","writeContent":"fixture"},"reason":"验证 fixture 文件写入"}}`)
		_, e = tool.Call(ctx, body, nil)
		must(e)
		_, e = tool.Call(ctx, body, nil)
		must(e)
		rows, count, e := store.Scans(ctx, user, p.ID, 1, 20)
		must(e)
		if count != 2 || rows[0].TaskID == nil || *rows[0].TaskID != task.ID {
			t.Fatalf("AI scan not bound/idempotent: %+v", rows)
		}
		var opts app.ScanOptions
		must(json.Unmarshal(rows[0].Options, &opts))
		if opts.RedisExploit == nil || opts.RedisExploit.WriteContent != "fixture" || opts.BruteForce {
			t.Fatal("AI scan changed capability selection")
		}
		_, e = store.CancelScan(ctx, user, p.ID, rows[0].ID)
		must(e)
	}
	connector, e := airuntime.NewTaskGraphConnector(dsn)
	must(e)
	connection, e := connector.OpenForExecution(ctx, execution)
	must(e)
	defer connection.Close()
	evidence, _ := json.Marshal(map[string]any{"kind": app.Kind, "projectId": p.ID, "observationId": findings[0].ObservationID, "recommendation": "限制服务访问"})
	_, e = (&artexdb.DB{DB: connection}).Exploration(task.ExplorationID).RecordFinding(ctx, artexdb.RecordFindingInput{TaskID: task.ID, Name: "经复核的服务配置风险", VulnClass: "配置", Severity: "medium", Summary: "fixture evidence", Evidence: string(evidence), Worker: "worker", AssetIDs: []int64{p.AssetID}})
	must(e)
	_, total, e = store.Findings(ctx, user, p.ID, 1, 20)
	must(e)
	if total != 2 {
		t.Fatal("AI evidence was not attributed")
	}
	// An AI confirmation of an existing scanner finding must link the same risk.
	_, e = (&artexdb.DB{DB: connection}).Exploration(task.ExplorationID).RecordFinding(ctx, artexdb.RecordFindingInput{TaskID: task.ID, Name: "未授权访问", VulnClass: "服务安全配置", Severity: "high", Summary: "confirmed fixture evidence", Evidence: string(evidence), Worker: "worker", AssetIDs: []int64{p.AssetID}})
	must(e)
	var links int
	must(db.Raw(`SELECT count(*) FROM ai_finding_risk_link WHERE task_id=? AND vulnerability_id=?`, task.ID, *findings[0].VulnerabilityID).Row().Scan(&links))
	if links != 1 {
		t.Fatal("deduplicated AI confirmation missing risk link")
	}
	_, total, e = store.Findings(ctx, user, p.ID, 1, 20)
	must(e)
	if total != 2 {
		t.Fatal("AI confirmation duplicated the scanner risk")
	}
	must(store.SaveReport(ctx, execution, "# 内网评估报告\n测试证据与实际完成范围。"))
	runs, e := store.Runs(ctx, user, p.ID)
	must(e)
	reportSaved := false
	for _, item := range runs {
		if item.ID == run.ID && item.Report != "" {
			reportSaved = true
		}
	}
	if len(runs) != 2 || !reportSaved {
		t.Fatal("report not saved")
	}
	if e = store.DeleteConversation(ctx, user, run.TaskID); !errors.Is(e, app.ErrNotFound) {
		t.Fatal("background task accepted conversation deletion", e)
	}
	must(store.DeleteConversation(ctx, user, chat.TaskID))
	must(store.DeleteConversation(ctx, user, chat.TaskID))
	if _, e = store.Conversation(ctx, user, chat.TaskID); !errors.Is(e, app.ErrNotFound) {
		t.Fatal("deleted chat still visible", e)
	}
	if _, e = store.Conversation(ctx, user, run.TaskID); !errors.Is(e, app.ErrNotFound) {
		t.Fatal("deleted conversation visible")
	}
	// Cancelled jobs cannot publish newly acquired evidence.
	_, e = f.CreateScan(ctx, user, p2.ID, app.CreateScan{RequestID: uuid.NewString(), Mode: "discovery"})
	must(e)
	claimed, _, e = store.ClaimScan(ctx)
	must(e)
	_, e = store.CancelScan(ctx, user, p2.ID, claimed.ID)
	must(e)
	must(store.FinishScan(ctx, *claimed, output, nil))
	done, e = store.GetScan(ctx, user, p2.ID, claimed.ID)
	must(e)
	if done.Status != "cancelled" || done.ObservationCount != 0 {
		t.Fatal("cancelled scan published evidence")
	}
	// An interrupted multi-batch save preserves committed evidence and exposes
	// a partial result instead of silently discarding it or declaring success.
	_, e = f.CreateScan(ctx, user, p2.ID, app.CreateScan{RequestID: uuid.NewString(), Mode: "discovery"})
	must(e)
	claimed, _, e = store.ClaimScan(ctx)
	must(e)
	batch := app.ScanOutput{EngineVersion: "fixture"}
	for i := 0; i < 200; i++ {
		batch.Observations = append(batch.Observations, app.Observation{IP: "10.20.30.1", Kind: "HOST", Status: uuid.NewString(), Details: json.RawMessage(`{}`)})
	}
	batch.Observations = append(batch.Observations, app.Observation{IP: "10.20.30.2", Kind: "HOST", Details: json.RawMessage(`{}`)})
	if e = store.FinishScan(ctx, *claimed, batch, nil); e == nil {
		t.Fatal("invalid second batch accepted")
	}
	must(store.FinishScan(ctx, *claimed, app.ScanOutput{}, errors.New("fixture interrupted save")))
	done, e = store.GetScan(ctx, user, p2.ID, claimed.ID)
	must(e)
	if done.Status != "partial" || done.ObservationCount != 200 {
		t.Fatalf("partial evidence lost: %+v", done)
	}
	must(store.DeleteProject(ctx, user, p2.ID))
	if _, e = store.GetProject(ctx, user, p2.ID, false); !errors.Is(e, app.ErrNotFound) {
		t.Fatal("deleted project visible")
	}
	// An old scanner's false HTTP match must not contaminate the inventory.
	// Keep the immutable scanner observation while correcting its projection.
	serviceProject, e := f.CreateProject(ctx, user, app.CreateProject{DisplayName: "服务识别", OrganizationID: org, CIDRs: []string{"10.20.30.1"}, Ports: []int{3306, 13306}})
	must(e)
	for _, mysqlDenial := range []bool{false, true} {
		_, e = f.CreateScan(ctx, user, serviceProject.ID, app.CreateScan{RequestID: uuid.NewString(), Mode: "discovery"})
		must(e)
		claimed, _, e = store.ClaimScan(ctx)
		must(e)
		details := json.RawMessage(`{"service":"http","version":"1.1","banner":"HTTP/1.1 200 OK"}`)
		if mysqlDenial {
			details = json.RawMessage(`{"service":"http","product":"Open Lighting Architecture daemon","banner":"H j Host 'fixture-client' is not allowed to connect to this MySQL server"}`)
		}
		must(store.FinishScan(ctx, *claimed, app.ScanOutput{Observations: []app.Observation{
			{IP: "10.20.30.1", Port: 3306, Kind: "SERVICE", Status: "identified", Details: details},
			{IP: "10.20.30.1", Port: 13306, Kind: "SERVICE", Status: "identified", Details: json.RawMessage(`{"service":"http","banner":"HTTP/1.1 200 OK"}`)},
		}}, nil))
	}
	serviceRows, _, e := store.Services(ctx, user, serviceProject.ID, 1, 20)
	must(e)
	if len(serviceRows) != 2 || serviceRows[0].ServiceName != "mysql" || serviceRows[0].Version != "" || serviceRows[1].ServiceName != "http" {
		t.Fatalf("incorrect service projection: %+v", serviceRows)
	}
	var canonicalName, rawName string
	must(db.Raw(`SELECT payload->>'serviceName' FROM asset_observation WHERE asset_id=?`, serviceRows[0].AssetID).Row().Scan(&canonicalName))
	must(db.Raw(`SELECT details->>'service' FROM intranet_observation WHERE id=?`, serviceRows[0].ObservationID).Row().Scan(&rawName))
	if canonicalName != "mysql" || rawName != "http" {
		t.Fatalf("inventory or source evidence changed incorrectly: %s %s", canonicalName, rawName)
	}
	input := app.CreateScan{RequestID: uuid.NewString(), Mode: "assessment", Targets: []string{"10.20.30.1"}, Ports: []int{3306}, Options: app.ScanOptions{InventoryTool: "impacket"}}
	inventory, e := f.CreateScan(ctx, user, serviceProject.ID, input)
	must(e)
	var selected app.ScanOptions
	must(json.Unmarshal(inventory.Options, &selected))
	if selected.InventoryTool != "impacket" {
		t.Fatal("inventory tool was not persisted")
	}
	input.Ports = []int{445}
	if _, e = f.CreateScan(ctx, user, serviceProject.ID, input); !errors.Is(e, app.ErrInvalid) {
		t.Fatal("inventory accepted port outside project scope", e)
	}
	claimed, _, e = store.ClaimScan(ctx)
	must(e)
	must(store.FinishScan(ctx, *claimed, app.ScanOutput{EngineVersion: "Impacket fixture", Observations: []app.Observation{{IP: "10.20.30.1", Port: 3306, Kind: "SERVICE", Status: "SMB 协议协商成功", Details: json.RawMessage(`{"source":"impacket","service":"smb","signing_required":true}`)}}}, nil))
	done, e = store.GetScan(ctx, user, serviceProject.ID, inventory.ID)
	must(e)
	if done.Status != "succeeded" || done.ObservationCount != 1 || done.FindingCount != 0 {
		t.Fatalf("inventory evidence not saved correctly: %+v", done)
	}
	netPorts := app.NetexecInventoryPorts(445)
	netProject, e := f.CreateProject(ctx, user, app.CreateProject{DisplayName: "NetExec 盘点", OrganizationID: org, CIDRs: []string{"10.20.30.1"}, Ports: netPorts})
	must(e)
	netInput := app.CreateScan{RequestID: uuid.NewString(), Mode: "assessment", Targets: []string{"10.20.30.1"}, Ports: []int{445}, Options: app.ScanOptions{InventoryTool: "netexec", InventoryPort: 445}}
	if _, e = f.CreateScan(ctx, user, netProject.ID, netInput); !errors.Is(e, app.ErrInvalid) {
		t.Fatal("NetExec accepted missing auxiliary ports", e)
	}
	netInput.Ports = netPorts
	netScan, e := f.CreateScan(ctx, user, netProject.ID, netInput)
	must(e)
	var netOptions app.ScanOptions
	must(json.Unmarshal(netScan.Options, &netOptions))
	if netOptions.InventoryTool != "netexec" || netOptions.InventoryPort != 445 {
		t.Fatal("NetExec selection was not persisted")
	}
	claimed, _, e = store.ClaimScan(ctx)
	must(e)
	if claimed == nil || claimed.ID != netScan.ID {
		t.Fatal("NetExec scan was not claimable")
	}
	must(store.FinishScan(ctx, *claimed, app.ScanOutput{EngineVersion: "NetExec fixture", Observations: []app.Observation{{IP: "10.20.30.1", Port: 445, Kind: "SERVICE", Status: "盘点完成", Details: json.RawMessage(`{"source":"netexec","service":"smb"}`)}}}, nil))
	done, e = store.GetScan(ctx, user, netProject.ID, netScan.ID)
	must(e)
	if done.Status != "succeeded" || done.ObservationCount != 1 || done.FindingCount != 0 {
		t.Fatalf("NetExec evidence not saved correctly: %+v", done)
	}
}
