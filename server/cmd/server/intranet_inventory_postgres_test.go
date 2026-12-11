package main

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/google/uuid"
	wiring "github.com/yyhuni/lunafox/server/internal/bootstrap/wiring/intranet"
	app "github.com/yyhuni/lunafox/server/internal/modules/intranet/application"
	"gorm.io/gorm"
)

func TestIntranetInventoryPostgres(t *testing.T) {
	db, _ := openIntranetTestDB(t)
	ctx := context.Background()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	store := wiring.NewIntranetStoreAdapter(db)
	f := &app.Facade{Store: store, Scanner: intranetTestScanner{}}
	var user, other, org int
	must(db.Raw(`INSERT INTO auth_user(username,password) VALUES(?,'unused') RETURNING id`, uuid.NewString()).Row().Scan(&user))
	must(db.Raw(`INSERT INTO auth_user(username,password) VALUES(?,'unused') RETURNING id`, uuid.NewString()).Row().Scan(&other))
	must(db.Raw(`INSERT INTO organization(name) VALUES(?) RETURNING id`, uuid.NewString()).Row().Scan(&org))
	p, e := f.CreateProject(ctx, user, app.CreateProject{DisplayName: "扫描快照", OrganizationID: org, CIDRs: []string{"192.0.2.0/24"}, Ports: []int{80, 443, 3306}})
	must(e)
	t.Cleanup(func() {
		db.Exec(`UPDATE intranet_scan SET status='cancelled',lease_token=NULL,lease_until=NULL WHERE project_id=? AND status IN ('queued','running','cancelling')`, p.ID)
	})
	start := func(mode string) *app.Scan {
		t.Helper()
		created, e := f.CreateScan(ctx, user, p.ID, app.CreateScan{RequestID: uuid.NewString(), Mode: mode})
		must(e)
		claimed, _, e := store.ClaimScan(ctx)
		must(e)
		if claimed == nil || claimed.ID != created.ID {
			t.Fatal("fixture scan was not claimed")
		}
		return claimed
	}
	observation := func(ip string, port int, details string) app.Observation {
		return app.Observation{IP: ip, Port: port, Kind: "SERVICE", Status: "fixture", Details: json.RawMessage(details)}
	}
	check := func(scan string, hosts, services int64) *app.Inventory {
		t.Helper()
		inventory, e := store.Inventory(ctx, user, p.ID, 300, 500)
		must(e)
		if inventory.HostCount != hosts || inventory.ServiceCount != services || int64(len(inventory.Hosts)) != hosts || int64(len(inventory.Services)) != services {
			t.Fatalf("unexpected inventory: %+v", inventory)
		}
		if scan == "" {
			if inventory.Source != nil {
				t.Fatal("unsuccessful scan selected as inventory")
			}
		} else if inventory.Source == nil || inventory.Source.ScanID != scan || inventory.Source.FinishedAt.IsZero() {
			t.Fatalf("wrong inventory provenance: %+v", inventory.Source)
		}
		project, e := store.GetProject(ctx, user, p.ID, false)
		must(e)
		projects, total, e := store.ListProjects(ctx, user, org, 1, 20)
		must(e)
		overview, e := store.Overview(ctx, user, org, p.ID)
		must(e)
		if project.HostCount != hosts || project.ServiceCount != services || total != 1 || projects[0].HostCount != hosts || projects[0].ServiceCount != services || overview.HostCount != hosts || overview.ServiceCount != services {
			t.Fatal("inventory and project/overview counts disagree")
		}
		hostRows, hostTotal, e := store.Hosts(ctx, user, p.ID, 1, 1)
		must(e)
		serviceRows, serviceTotal, e := store.Services(ctx, user, p.ID, 1, 1)
		must(e)
		if hostTotal != hosts || serviceTotal != services || int64(len(hostRows)) != min(hosts, 1) || int64(len(serviceRows)) != min(services, 1) {
			t.Fatal("pagination does not use current inventory")
		}
		graph, e := f.Topology(ctx, user, p.ID)
		must(e)
		var graphHosts, graphServices int64
		for _, node := range graph.Nodes {
			if node.Kind == "host" {
				graphHosts++
			}
			if node.Kind == "service" {
				graphServices++
			}
		}
		if graphHosts != hosts || graphServices != services || !reflect.DeepEqual(graph.InventorySource, inventory.Source) {
			t.Fatal("topology does not use the inventory snapshot")
		}
		return inventory
	}
	check("", 0, 0)
	if _, e = store.Inventory(ctx, other, p.ID, 300, 500); !errors.Is(e, app.ErrNotFound) {
		t.Fatal("inventory leaked across owners", e)
	}
	first := start("discovery")
	must(store.FinishScan(ctx, *first, app.ScanOutput{Observations: []app.Observation{
		observation("192.0.2.1", 80, `{"hostname":"old-host","os":"old-os","service":"http","version":"old-version","banner":"old-banner"}`),
		observation("192.0.2.1", 443, `{"service":"https"}`),
		observation("192.0.2.2", 80, `{"service":"http"}`),
	}}, nil))
	original := check(first.ID, 2, 3)
	firstHost, firstService := original.Hosts[0], original.Services[0]

	// A later save can commit evidence in its first batch and fail in its next
	// batch. Neither the running batch nor the partial terminal result is current.
	interrupted := start("discovery")
	batch := app.ScanOutput{}
	for i := 0; i < 200; i++ {
		o := observation("192.0.2.3", 80, `{"hostname":"partial-host","service":"partial"}`)
		o.Status = uuid.NewString()
		batch.Observations = append(batch.Observations, o)
	}
	batch.Observations = append(batch.Observations, observation("198.51.100.1", 80, `{}`))
	if e = store.FinishScan(ctx, *interrupted, batch, nil); e == nil {
		t.Fatal("invalid second batch accepted")
	}
	check(first.ID, 2, 3)
	must(store.FinishScan(ctx, *interrupted, app.ScanOutput{}, errors.New("fixture interrupted save")))
	partial, e := store.GetScan(ctx, user, p.ID, interrupted.ID)
	must(e)
	if partial.Status != "partial" || partial.ObservationCount != 200 {
		t.Fatalf("partial history lost: %+v", partial)
	}
	check(first.ID, 2, 3)

	failed := start("discovery")
	must(store.FinishScan(ctx, *failed, app.ScanOutput{}, errors.New("fixture failure")))
	check(first.ID, 2, 3)
	cancelled := start("discovery")
	_, e = store.CancelScan(ctx, user, p.ID, cancelled.ID)
	must(e)
	must(store.FinishScan(ctx, *cancelled, app.ScanOutput{Observations: []app.Observation{observation("192.0.2.4", 80, `{}`)}}, nil))
	check(first.ID, 2, 3)
	incomplete := start("discovery")
	must(store.FinishScan(ctx, *incomplete, app.ScanOutput{Incomplete: true, Observations: []app.Observation{observation("192.0.2.5", 80, `{}`)}}, nil))
	check(first.ID, 2, 3)

	second := start("discovery")
	check(first.ID, 2, 3)
	must(store.FinishScan(ctx, *second, app.ScanOutput{Observations: []app.Observation{
		observation("192.0.2.1", 80, `{"service":"http"}`),
		observation("192.0.2.3", 3306, `{"hostname":false,"computer_name":"new-host","service":"http","version":"false-http-version","banner":"H j Host 'fixture-client' is not allowed to connect to this MySQL server"}`),
	}}, nil))
	current := check(second.ID, 2, 2)
	if current.Hosts[0].IP != "192.0.2.1" || current.Hosts[0].Hostname != "" || current.Hosts[0].OperatingSystem != "" || current.Hosts[0].ServiceCount != 1 || current.Hosts[1].IP != "192.0.2.3" || current.Hosts[1].Hostname != "new-host" {
		t.Fatalf("old hosts or host fields leaked into latest scan: %+v", current.Hosts)
	}
	if current.Services[0].Port != 80 || current.Services[0].ServiceName != "http" || current.Services[0].Version != "" || current.Services[0].Banner != "" || current.Services[1].ServiceName != "mysql" || current.Services[1].Version != "" {
		t.Fatalf("old ports/fingerprints leaked into latest scan: %+v", current.Services)
	}
	if current.Hosts[0].ID != firstHost.ID || current.Hosts[0].AssetID != firstHost.AssetID || current.Services[0].ID != firstService.ID || current.Services[0].AssetID != firstService.AssetID {
		t.Fatal("snapshot replaced canonical asset identities")
	}

	// Run the actual upgrade SQL over accumulated historical rows, in an
	// isolated transaction. Rebuilt results must equal runtime projections.
	backfill := func(want *app.Inventory) {
		t.Helper()
		rollback := errors.New("rollback migration rehearsal")
		e := db.Transaction(func(tx *gorm.DB) error {
			for _, direction := range []string{"down", "up"} {
				raw, e := migrationsFS.ReadFile("migrations/000117_intranet_inventory_snapshots." + direction + ".sql")
				if e != nil {
					return e
				}
				if e = tx.Exec(string(raw)).Error; e != nil {
					return e
				}
			}
			rebuilt, e := wiring.NewIntranetStoreAdapter(tx).Inventory(ctx, user, p.ID, 300, 500)
			if e != nil {
				return e
			}
			if !reflect.DeepEqual(want, rebuilt) {
				t.Errorf("historical backfill differs from runtime inventory:\nwant %+v / %+v\ngot %+v / %+v", want.Hosts, want.Services, rebuilt.Hosts, rebuilt.Services)
			}
			return rollback
		})
		if !errors.Is(e, rollback) {
			t.Fatal(e)
		}
	}
	backfill(current)

	older := start("discovery")
	newer := start("discovery")
	must(store.FinishScan(ctx, *newer, app.ScanOutput{Observations: []app.Observation{observation("192.0.2.1", 443, `{"service":"https","version":"new"}`)}}, nil))
	check(newer.ID, 1, 1)
	must(store.FinishScan(ctx, *older, app.ScanOutput{Observations: []app.Observation{observation("192.0.2.6", 80, `{"service":"http"}`)}}, nil))
	current = check(newer.ID, 1, 1)
	backfill(current)

	assessment := start("assessment")
	must(store.FinishScan(ctx, *assessment, app.ScanOutput{Observations: []app.Observation{observation("192.0.2.7", 80, `{"service":"http"}`)}}, nil))
	check(assessment.ID, 1, 1)
	// A directory-only snapshot never supersedes network inventory.
	must(db.Exec(`INSERT INTO intranet_scan(id,project_id,request_id,request_hash,mode,targets,ports,status,finished_at)
 VALUES(?,?,?,'fixture','bloodhound','[]','[]','succeeded',clock_timestamp())`, uuid.NewString(), p.ID, uuid.NewString()).Error)
	check(assessment.ID, 1, 1)

	empty := start("discovery")
	must(store.FinishScan(ctx, *empty, app.ScanOutput{}, nil))
	current = check(empty.ID, 0, 0)
	failed = start("discovery")
	must(store.FinishScan(ctx, *failed, app.ScanOutput{}, errors.New("fixture failure after empty snapshot")))
	check(empty.ID, 0, 0)
	backfill(current)
	_, total, e := store.Observations(ctx, user, p.ID, first.ID, 1, 20)
	must(e)
	if total != 3 {
		t.Fatal("replacing inventory deleted history")
	}
}
