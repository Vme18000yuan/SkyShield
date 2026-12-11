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
	app "github.com/yyhuni/lunafox/server/internal/modules/intranet/application"
	"github.com/yyhuni/lunafox/server/internal/modules/intranet/handler"
	"github.com/yyhuni/lunafox/server/internal/modules/intranet/router"
)

func TestIntranetCancellationPostgres(t *testing.T) {
	db, _ := openIntranetTestDB(t)
	ctx := context.Background()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	var owner, other, org int
	must(db.Raw(`INSERT INTO auth_user(username,password) VALUES(?,'unused') RETURNING id`, uuid.NewString()).Row().Scan(&owner))
	must(db.Raw(`INSERT INTO auth_user(username,password) VALUES(?,'unused') RETURNING id`, uuid.NewString()).Row().Scan(&other))
	must(db.Raw(`INSERT INTO organization(name) VALUES(?) RETURNING id`, uuid.NewString()).Row().Scan(&org))
	store := wiring.NewIntranetStoreAdapter(db)
	f := &app.Facade{Store: store, Scanner: intranetTestScanner{}}
	var projectIDs []string
	t.Cleanup(func() {
		for _, id := range projectIDs {
			db.Exec(`UPDATE intranet_scan SET status='cancelled',lease_token=NULL,lease_until=NULL WHERE project_id=? AND status IN ('queued','running','cancelling')`, id)
		}
	})
	create := func() *app.Project {
		t.Helper()
		p, e := f.CreateProject(ctx, owner, app.CreateProject{DisplayName: "停止测绘", OrganizationID: org, CIDRs: []string{"192.0.2.1"}, Ports: []int{80}})
		must(e)
		projectIDs = append(projectIDs, p.ID)
		return p
	}
	enqueue := func(project string) *app.Scan {
		t.Helper()
		s, e := f.CreateScan(ctx, owner, project, app.CreateScan{RequestID: uuid.NewString(), Mode: "discovery"})
		must(e)
		return s
	}
	state := func(project, scan, want string) *app.Scan {
		t.Helper()
		s, e := store.GetScan(ctx, owner, project, scan)
		must(e)
		if s.Status != want {
			t.Fatalf("scan %s: got %s want %s", scan, s.Status, want)
		}
		return s
	}
	p, separate := create(), create()
	completed := enqueue(p.ID)
	claimed, _, e := store.ClaimScan(ctx)
	must(e)
	if claimed == nil || claimed.ID != completed.ID {
		t.Fatal("fixture not claimed")
	}
	must(store.FinishScan(ctx, *claimed, app.ScanOutput{Observations: []app.Observation{{IP: "192.0.2.1", Port: 80, Kind: "PORT", Status: "open", Details: json.RawMessage(`{}`)}}}, nil))
	running := enqueue(p.ID)
	claimed, _, e = store.ClaimScan(ctx)
	must(e)
	if claimed == nil || claimed.ID != running.ID {
		t.Fatal("fixture not claimed")
	}
	queued, secondQueued := enqueue(p.ID), enqueue(p.ID)
	unrelated := enqueue(separate.ID)
	project, e := store.GetProject(ctx, owner, p.ID, false)
	must(e)
	if project.ActiveScanCount != 3 {
		t.Fatal("project did not advertise active scans")
	}

	actor := other
	engine := gin.New()
	group := engine.Group("/v1", func(c *gin.Context) { c.Set("userClaims", &auth.Claims{UserID: actor}) })
	router.RegisterIntranetRoutes(group, &handler.Handler{App: f})
	stop := func(want int) {
		t.Helper()
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/intranetProjects/"+p.ID+"/scans/cancel", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		engine.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("stop HTTP %d: %s", res.Code, res.Body.String())
		}
	}
	stop(http.StatusNotFound)
	state(p.ID, running.ID, "running")
	actor = owner
	var role string
	must(db.Raw(`SELECT role FROM tenant_membership WHERE user_id=?`, owner).Row().Scan(&role))
	must(db.Exec(`UPDATE tenant_membership SET role='viewer' WHERE user_id=?`, owner).Error)
	stop(http.StatusNotFound)
	must(db.Exec(`UPDATE tenant_membership SET role=? WHERE user_id=?`, role, owner).Error)
	stop(http.StatusOK)
	state(p.ID, running.ID, "cancelling")
	state(p.ID, queued.ID, "cancelled")
	state(p.ID, secondQueued.ID, "cancelled")
	state(separate.ID, unrelated.ID, "queued")
	state(p.ID, completed.ID, "succeeded")
	if e = store.DeleteProject(ctx, owner, p.ID); !errors.Is(e, app.ErrBusy) {
		t.Fatal("project deleted before live scanner stopped", e)
	}
	if ok, err := store.RenewScan(ctx, *claimed, "fixture"); err != nil || ok {
		t.Fatal("cancelled scan renewed its lease", err)
	}
	must(store.FinishScan(ctx, *claimed, app.ScanOutput{}, context.Canceled))
	state(p.ID, running.ID, "cancelled")
	count, e := store.CancelScans(ctx, owner, p.ID)
	must(e)
	if count != 0 {
		t.Fatal("terminal scans were cancelled again")
	}
	project, e = store.GetProject(ctx, owner, p.ID, false)
	must(e)
	if project.ActiveScanCount != 0 || project.HostCount != 1 {
		t.Fatal("stop changed successful inventory or left project busy")
	}
	must(store.DeleteProject(ctx, owner, p.ID))
	var observations int64
	must(db.Raw(`SELECT count(*) FROM intranet_observation WHERE scan_id=?`, completed.ID).Scan(&observations).Error)
	if observations != 1 {
		t.Fatal("stop/delete removed historical evidence")
	}
	_, e = store.CancelScan(ctx, owner, separate.ID, unrelated.ID)
	must(e)

	// An expired (or missing) lease can be stopped without waiting for another
	// scan to finish. A repeat stop preserves the terminal timestamp.
	staleProject := create()
	stale := enqueue(staleProject.ID)
	must(db.Exec(`UPDATE intranet_scan SET status='running',lease_token=?::uuid,lease_until=clock_timestamp()-interval '1 second' WHERE id=?`, uuid.NewString(), stale.ID).Error)
	stopped, e := store.CancelScan(ctx, owner, staleProject.ID, stale.ID)
	must(e)
	if stopped.Status != "cancelled" || stopped.FinishedAt == nil || stopped.LeaseToken != "" {
		t.Fatal("expired running scan did not stop")
	}
	repeated, e := store.CancelScan(ctx, owner, staleProject.ID, stale.ID)
	must(e)
	if !repeated.FinishedAt.Equal(*stopped.FinishedAt) {
		t.Fatal("repeated stop changed completion time")
	}
	missing := enqueue(staleProject.ID)
	must(db.Exec(`UPDATE intranet_scan SET status='cancelling',lease_until=NULL WHERE id=?`, missing.ID).Error)
	must(store.ExpireScans(ctx))
	state(staleProject.ID, missing.ID, "cancelled")

	// Project deletion itself also reconciles abandoned work, but never clears
	// a healthy lease in another project.
	abandoned := enqueue(staleProject.ID)
	must(db.Exec(`UPDATE intranet_scan SET status='running',lease_until=clock_timestamp()-interval '1 second' WHERE id=?`, abandoned.ID).Error)
	live := enqueue(separate.ID)
	must(db.Exec(`UPDATE intranet_scan SET status='running',lease_token=?::uuid,lease_until=clock_timestamp()+interval '90 seconds' WHERE id=?`, uuid.NewString(), live.ID).Error)
	must(store.DeleteProject(ctx, owner, staleProject.ID))
	var status string
	must(db.Raw(`SELECT status FROM intranet_scan WHERE id=?`, abandoned.ID).Row().Scan(&status))
	if status != "failed" {
		t.Fatal("abandoned scan not reconciled before deletion")
	}
	must(store.ExpireScans(ctx))
	state(separate.ID, live.ID, "running")
}
