package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/yyhuni/lunafox/server/internal/airuntime"
	"github.com/yyhuni/lunafox/server/internal/aivuln"
	"github.com/yyhuni/lunafox/server/internal/auth"
	firmwarewiring "github.com/yyhuni/lunafox/server/internal/bootstrap/wiring/firmware"
	networkwiring "github.com/yyhuni/lunafox/server/internal/bootstrap/wiring/intranet"
	workbenchwiring "github.com/yyhuni/lunafox/server/internal/bootstrap/wiring/workbench"
	settingsrepo "github.com/yyhuni/lunafox/server/internal/modules/aisettings/repository"
	app "github.com/yyhuni/lunafox/server/internal/modules/aiworkbench/application"
	"github.com/yyhuni/lunafox/server/internal/modules/aiworkbench/handler"
	infra "github.com/yyhuni/lunafox/server/internal/modules/aiworkbench/infrastructure"
	repo "github.com/yyhuni/lunafox/server/internal/modules/aiworkbench/repository"
	"github.com/yyhuni/lunafox/server/internal/modules/aiworkbench/router"
	assets "github.com/yyhuni/lunafox/server/internal/modules/assetregistry/application"
	firmwareapp "github.com/yyhuni/lunafox/server/internal/modules/firmware/application"
	networkapp "github.com/yyhuni/lunafox/server/internal/modules/intranet/application"
	workbenchapp "github.com/yyhuni/lunafox/server/internal/modules/workbench/application"
	workbenchhandler "github.com/yyhuni/lunafox/server/internal/modules/workbench/handler"
	workbenchinfra "github.com/yyhuni/lunafox/server/internal/modules/workbench/infrastructure"
	"gorm.io/gorm"
)

func TestAIResourceDeletionPostgres(t *testing.T) {
	db, _ := openIntranetTestDB(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var owner, other, target int
	must(db.Raw(`INSERT INTO auth_user(username,password) VALUES(?,'unused') RETURNING id`, uuid.NewString()).Row().Scan(&owner))
	must(db.Raw(`INSERT INTO auth_user(username,password) VALUES(?,'unused') RETURNING id`, uuid.NewString()).Row().Scan(&other))
	must(db.Raw(`INSERT INTO target(name,type) VALUES(?,'domain') RETURNING id`, uuid.NewString()+".invalid").Row().Scan(&target))
	root := t.TempDir()
	userRoot := filepath.Join(root, assets.DefaultTenantID, fmt.Sprintf("user-%d", owner))
	put := func(name string) {
		t.Helper()
		path := filepath.Join(userRoot, name)
		must(os.MkdirAll(filepath.Dir(path), 0700))
		must(os.WriteFile(path, []byte("fixture artifact"), 0600))
	}
	exists := func(name string) bool { _, err := os.Stat(filepath.Join(userRoot, name)); return err == nil }
	store := repo.NewResourceDeletionStore(db)
	service := &app.ResourceDeletionService{Store: store, Files: infra.ResourceArtifacts{Root: root}}
	conversations := repo.NewConversationStore(db)
	chat := handler.NewConversationHandler(app.NewConversationFacade(conversations, nil, nil, nil))
	chat.SetWorkspaceFiles(app.NewWorkspaceFilesFacade(conversations, infra.NewChatFileStorage(root)))
	chat.Deletion = service
	actor := owner
	engine := gin.New()
	group := engine.Group("/v1", func(c *gin.Context) { c.Set("userClaims", &auth.Claims{UserID: actor}) })
	router.RegisterAIWorkbenchRoutes(group, chat)
	router.RegisterAIResourceDeletionRoutes(group, &handler.ResourceDeletionHandler{Service: service})
	request := func(method, path, body string, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	newChat := func() (string, string, int) {
		t.Helper()
		id, run := uuid.NewString(), uuid.NewString()
		_, err := conversations.CreateConversation(ctx, owner, id, "delete fixture")
		must(err)
		must(db.Exec(`INSERT INTO ai_run(id,tenant_id,owner_user_id,conversation_id,status,lease_owner,lease_until) VALUES(?,?,?,?,'completed',?,clock_timestamp()-interval '1 second')`, run, assets.DefaultTenantID, owner, id, uuid.NewString()).Error)
		var risk int
		must(db.Raw(`INSERT INTO vulnerability(target_id,url,vuln_type,severity,source,description) VALUES(?,?,'fixture','high','ai','saved vulnerability') RETURNING id`, target, "https://fixture.invalid/"+id).Row().Scan(&risk))
		must(db.Exec(`INSERT INTO ai_conversation_vulnerability_report(tenant_id,owner_user_id,conversation_id,run_id,tool_use_id,input_hash,vulnerability_id,report,evidence) VALUES(?,?,?,?,?,?,?,'{}','[{"name":"proof.txt","source":"artifact","text":"saved proof"}]')`, assets.DefaultTenantID, owner, id, run, "proof", strings.Repeat("a", 64), risk).Error)
		put(filepath.Join("work", "sessions", id, "cmd-output", "output.txt"))
		put(filepath.Join("transcripts", id+".jsonl"))
		put(filepath.Join("traffic", "conversation-"+id, "_index", "index.sqlite"))
		return id, run, risk
	}
	t.Run("workspace deletion removes only matching attachment records", func(t *testing.T) {
		id, _, _ := newChat()
		otherID, _, _ := newChat()
		file := "uploads/test_%.txt"
		sibling := "uploads/testX123.txt"
		for _, cid := range []string{id, otherID} {
			for _, relative := range []string{file, sibling} {
				put(filepath.Join("work", "sessions", cid, relative))
				must(conversations.SaveChatAttachment(ctx, owner, "session", cid, app.ChatAttachment{
					ID: uuid.NewString(), Name: filepath.Base(relative), Path: relative, Size: 16,
				}))
			}
		}
		check := func(cid string, want int) {
			t.Helper()
			items, err := conversations.FindChatAttachments(ctx, owner, "session", cid, []string{file, sibling})
			must(err)
			if len(items) != want || want == 1 && items[0].Path != sibling {
				t.Fatalf("remaining attachments in %s: %+v", cid, items)
			}
		}
		base := "/v1/aiConversations/" + id + "/files?path="
		request(http.MethodDelete, base+"uploads/test_%25.txt&kind=directory", "", 409)
		check(id, 2)
		request(http.MethodDelete, base+"uploads/test_%25.txt&kind=file", "", 200)
		check(id, 1)
		request(http.MethodDelete, base+"uploads&kind=directory", "", 200)
		check(id, 0)
		check(otherID, 2)
		if exists(filepath.Join("work", "sessions", id, "uploads")) || !exists(filepath.Join("work", "sessions", otherID, file)) {
			t.Fatal("workspace file deletion crossed the selected directory boundary")
		}
	})
	t.Run("conversation keeps vulnerability evidence and deletes actual files", func(t *testing.T) {
		id, _, risk := newChat()
		otherID, _, _ := newChat()
		actor = other
		request(http.MethodDelete, "/v1/aiConversations/"+id, "", 404)
		actor = owner
		if !exists(filepath.Join("transcripts", id+".jsonl")) {
			t.Fatal("cross-owner removed files")
		}
		request(http.MethodDelete, "/v1/aiConversations/"+id+"?deleteVulnerabilities=false", "", 200)
		if exists(filepath.Join("transcripts", id+".jsonl")) || exists(filepath.Join("work", "sessions", id)) || exists(filepath.Join("traffic", "conversation-"+id)) {
			t.Fatal("deleted chat files remain")
		}
		if !exists(filepath.Join("transcripts", otherID+".jsonl")) {
			t.Fatal("unrelated chat removed")
		}
		var count int64
		must(db.Raw(`SELECT count(*) FROM vulnerability WHERE id=?`, risk).Scan(&count).Error)
		if count != 1 {
			t.Fatal("retained vulnerability missing")
		}
		evidence, err := aivuln.New(db, root, nil).EvidenceForVulnerability(ctx, owner, risk)
		must(err)
		if len(evidence) != 1 || evidence[0].Text != "saved proof" {
			t.Fatalf("retained proof missing: %+v", evidence)
		}
		request(http.MethodDelete, "/v1/aiConversations/"+id, "", 200)
	})
	t.Run("conversation yes deletes linked vulnerabilities only", func(t *testing.T) {
		id, _, risk := newChat()
		_, _, otherRisk := newChat()
		request(http.MethodPost, "/v1/aiConversationDeletions", fmt.Sprintf(`{"ids":[%q],"deleteVulnerabilities":true}`, id), 200)
		var count int64
		must(db.Raw(`SELECT count(*) FROM vulnerability WHERE id=?`, risk).Scan(&count).Error)
		if count != 0 {
			t.Fatal("linked vulnerability remains")
		}
		must(db.Raw(`SELECT count(*) FROM vulnerability WHERE id=?`, otherRisk).Scan(&count).Error)
		if count != 1 {
			t.Fatal("unrelated vulnerability deleted")
		}
	})
	t.Run("completed records are deleted in exact call boundaries", func(t *testing.T) {
		id, run, _ := newChat()
		var ids []string
		for _, kind := range []string{"tool_use", "tool_result", "tool_use", "tool_result"} {
			var n int64
			must(db.Raw(`INSERT INTO ai_conversation_activity(tenant_id,owner_user_id,conversation_id,run_id,kind,tool,tool_use_id,detail) VALUES(?,?,?,?,?,'test','same','saved output') RETURNING id`, assets.DefaultTenantID, owner, id, run, kind).Row().Scan(&n))
			ids = append(ids, strconv.FormatInt(n, 10))
		}
		body := request(http.MethodPost, "/v1/aiToolExecutionDeletions", fmt.Sprintf(`{"ids":[%q]}`, ids[0]), 200)
		if !bytes.Contains(body, []byte(`"ok":true`)) {
			t.Fatal(string(body))
		}
		var count int64
		must(db.Raw(`SELECT count(*) FROM ai_conversation_activity WHERE conversation_id=?`, id).Scan(&count).Error)
		if count != 2 {
			t.Fatalf("wrong call boundary: %d", count)
		}
		must(db.Exec(`UPDATE ai_run SET status='running',lease_until=clock_timestamp()+interval '30 seconds' WHERE id=?`, run).Error)
		body = request(http.MethodPost, "/v1/aiToolExecutionDeletions", fmt.Sprintf(`{"ids":[%q]}`, ids[2]), 200)
		if !bytes.Contains(body, []byte(`"ok":false`)) {
			t.Fatal("live call deleted")
		}
	})
	t.Run("task records and file cleanup preserve vulnerability choice", func(t *testing.T) {
		for _, remove := range []bool{false, true} {
			task, err := app.NewTaskFacade(repo.NewTaskStore(db), nil, nil).Create(ctx, app.CreateTaskInput{UserID: owner, Name: "delete task fixture", Goal: "fixture", TargetID: target})
			must(err)
			var risk int
			must(db.Raw(`INSERT INTO vulnerability(target_id,url,vuln_type,severity,source) VALUES(?,?,'fixture','low','ai') RETURNING id`, target, "https://fixture.invalid/"+uuid.NewString()).Row().Scan(&risk))
			var useID int64
			must(db.Transaction(func(tx *gorm.DB) error {
				// Fixture seeding only. Deletion below runs with every database fence enabled.
				if e := tx.Exec(`SET LOCAL session_replication_role=replica`).Error; e != nil {
					return e
				}
				var finding int64
				if e := tx.Raw(`INSERT INTO tianqiong_ai.findings(task_id,name,vulnclass,severity,status,summary,evidence) VALUES(?,'fixture','fixture','low','open','proof','saved proof') RETURNING id`, task.ID).Row().Scan(&finding); e != nil {
					return e
				}
				if e := tx.Exec(`INSERT INTO ai_finding_risk_link(finding_id,task_id,vulnerability_id) VALUES(?,?,?)`, finding, task.ID, risk).Error; e != nil {
					return e
				}
				return tx.Raw(`INSERT INTO tianqiong_ai.activity(exploration_id,kind,worker,tool,tool_use_id,detail,execution_id) VALUES(?,'tool_use','worker','fixture','call','output',?) RETURNING id`, task.ExplorationID, task.ActiveRun).Row().Scan(&useID)
			}))
			data, _ := json.Marshal(map[string]any{"ids": []string{strconv.FormatInt(useID, 10)}})
			body := request(http.MethodPost, "/v1/aiTaskToolExecutionDeletions", string(data), 200)
			if !bytes.Contains(body, []byte(`"ok":true`)) {
				t.Fatal(string(body))
			}
			put(filepath.Join("work", "tasks", strconv.FormatInt(task.ID, 10), "output"))
			put(fmt.Sprintf("transcripts/exp%d-main.jsonl", task.ExplorationID))
			put(fmt.Sprintf("transcripts/exp%d-worker-1.jsonl", task.ExplorationID))
			request(http.MethodDelete, fmt.Sprintf("/v1/aiTasks/%d?deleteVulnerabilities=%t", task.ID, remove), "", 200)
			if exists(fmt.Sprintf("transcripts/exp%d-main.jsonl", task.ExplorationID)) {
				t.Fatal("task transcript remains")
			}
			var count int64
			must(db.Raw(`SELECT count(*) FROM vulnerability WHERE id=?`, risk).Scan(&count).Error)
			if (count == 0) != remove {
				t.Fatalf("wrong task vulnerability choice: %t %d", remove, count)
			}
			if !remove {
				evidence, err := aivuln.New(db, root, nil).EvidenceForVulnerability(ctx, owner, risk)
				must(err)
				if len(evidence) != 1 || !strings.Contains(evidence[0].Text, "saved proof") {
					t.Fatalf("retained task proof inaccessible: %+v", evidence)
				}
			}

			if _, err := repo.NewTaskStore(db).GetTask(ctx, owner, task.ID); err == nil {
				t.Fatal("deleted task remains accessible")
			}
		}
	})
	t.Run("approval batches preserve active and foreign rows", func(t *testing.T) {
		id, run, _ := newChat()
		makeApproval := func(user int) int64 {
			var id int64
			must(db.Raw(`INSERT INTO ai_approval(tenant_id,owner_user_id,run_id,tool_name,tool_input,status,execution_status) VALUES(?,?,?,'fixture','{}','denied','not_executed') RETURNING id`, assets.DefaultTenantID, user, run).Row().Scan(&id))
			return id
		}
		mine, foreign := makeApproval(owner), makeApproval(other)
		body := request(http.MethodPost, "/v1/aiApprovalDeletions", fmt.Sprintf(`{"ids":["%d","%d"]}`, mine, foreign), 200)
		if !bytes.Contains(body, []byte(`"ok":true`)) || !bytes.Contains(body, []byte(`"ok":false`)) {
			t.Fatal(string(body))
		}
		var count int64
		must(db.Raw(`SELECT count(*) FROM ai_approval WHERE id=?`, foreign).Scan(&count).Error)
		if count != 1 {
			t.Fatal("foreign approval deleted")
		}
		pending := makeApproval(owner)
		must(db.Exec(`UPDATE ai_approval SET status='pending' WHERE id=?`, pending).Error)
		must(db.Exec(`UPDATE ai_run SET status='running',lease_until=clock_timestamp()+interval '30 seconds' WHERE id=?`, run).Error)
		if err := store.DeleteRecord(ctx, owner, "approval", pending); !errors.Is(err, app.ErrDeletionBusy) {
			t.Fatal("live approval removed", err)
		}
		_ = id
	})
	t.Run("cleanup survives restart and blocks late model recordings", func(t *testing.T) {
		id, run, _ := newChat()
		deferred := &app.ResourceDeletionService{Store: store}
		result, err := deferred.Delete(ctx, owner, "conversation", id, false)
		must(err)
		if !result.CleanupPending || !exists(filepath.Join("transcripts", id+".jsonl")) {
			t.Fatal("pending cleanup lost")
		}
		recording := settingsrepo.NewLLMUsageStore(db)
		must(recording.InsertLLMRecording(ctx, uuid.NewString(), airuntime.LLMUsageRecord{UserID: owner, ConversationID: id, ExecutionID: run, Status: "ok"}, airuntime.LLMRecordingLease{}, false, []byte("sealed fixture")))
		var count int64
		must(db.Raw(`SELECT count(*) FROM ai_llm_record WHERE conversation_id=?`, id).Scan(&count).Error)
		if count != 0 {
			t.Fatal("late recording resurrected payload")
		}
		retryCtx, cancel := context.WithCancel(ctx)
		restarted := &app.ResourceDeletionService{Store: store, Files: infra.ResourceArtifacts{Root: root}}
		restarted.Start(retryCtx)
		deadline := time.Now().Add(3 * time.Second)
		for exists(filepath.Join("transcripts", id+".jsonl")) && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
		must(restarted.Wait(context.Background()))
		if exists(filepath.Join("transcripts", id+".jsonl")) {
			t.Fatal("restart did not recover file cleanup")
		}
	})
	t.Run("task conversation cleans only main history and respects task files", func(t *testing.T) {
		var org int
		must(db.Raw(`INSERT INTO organization(name) VALUES(?) RETURNING id`, uuid.NewString()).Row().Scan(&org))
		f := &networkapp.Facade{Store: networkwiring.NewIntranetStoreAdapter(db), Scanner: intranetTestScanner{}}
		p, err := f.CreateProject(ctx, owner, networkapp.CreateProject{OrganizationID: org, DisplayName: "cleanup", CIDRs: []string{"192.0.2.1"}, Ports: []int{80}})
		must(err)
		run, err := f.CreateRun(ctx, owner, p.ID, networkapp.CreateRun{RequestID: uuid.NewString(), Goal: "fixture", Conversation: true})
		must(err)
		task, err := repo.NewTaskStore(db).GetTask(ctx, owner, run.TaskID)
		must(err)
		put(fmt.Sprintf("transcripts/exp%d-main.jsonl", task.ExplorationID))
		put(fmt.Sprintf("transcripts/exp%d-worker-1.jsonl", task.ExplorationID))
		put(fmt.Sprintf("work/tasks/%d/shared", task.ID))
		result, err := service.Delete(ctx, owner, "task_conversation", strconv.FormatInt(task.ID, 10), false)
		must(err)
		if result.CleanupPending || exists(fmt.Sprintf("transcripts/exp%d-main.jsonl", task.ExplorationID)) {
			t.Fatal("idle main transcript remains")
		}
		if !exists(fmt.Sprintf("work/tasks/%d/shared", task.ID)) || !exists(fmt.Sprintf("transcripts/exp%d-worker-1.jsonl", task.ExplorationID)) {
			t.Fatal("shared automatic task files removed")
		}
		if _, err = f.Store.Conversation(ctx, owner, task.ID); err == nil {
			t.Fatal("deleted main chat remains visible")
		}
		if _, err = repo.NewTaskStore(db).GetTask(ctx, owner, task.ID); err != nil {
			t.Fatal("chat deletion removed shared task", err)
		}
	})
	t.Run("code audit deletion with populated history and vulnerability choices", func(t *testing.T) {
		facade := &workbenchapp.Facade{Store: workbenchwiring.NewWorkbenchStoreAdapter(db), SkillDigest: workbenchinfra.SkillDigest()}
		auditHandler := &workbenchhandler.Handler{App: facade, Deletion: service}
		group.DELETE("/workbenchConversations/:conversation", auditHandler.Conversation)
		var org int
		must(db.Raw(`INSERT INTO organization(name) VALUES(?) RETURNING id`, uuid.NewString()).Row().Scan(&org))
		project, err := facade.CreateProject(ctx, owner, workbenchapp.CreateProject{DisplayName: "deletion fixture", OrganizationID: org})
		must(err)
		var archive bytes.Buffer
		zipWriter := zip.NewWriter(&archive)
		file, err := zipWriter.Create("src/main.go")
		must(err)
		_, err = file.Write([]byte("package fixture\n"))
		must(err)
		must(zipWriter.Close())
		revision, err := facade.Upload(ctx, owner, project.ID, "fixture.zip", archive.Bytes())
		must(err)

		for _, kind := range []string{"task_conversation", "task"} {
			for _, remove := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/deleteVulnerabilities=%t", kind, remove), func(t *testing.T) {
					run, err := facade.CreateRun(ctx, owner, project.ID, workbenchapp.CreateRun{RevisionID: revision.ID, RequestID: uuid.NewString(), Goal: "fixture", WorkerCount: 1, Conversation: true})
					must(err)
					task, err := repo.NewTaskStore(db).GetTask(ctx, owner, run.TaskID)
					must(err)
					var finding int64
					var risk int
					// Legacy linked inventory risks remain deletable. New code audit
					// findings stay private to the source project. Only fixture writes
					// bypass fences; every deletion below uses the real trigger guards.
					must(db.Transaction(func(tx *gorm.DB) error {
						if err := tx.Exec(`SET LOCAL session_replication_role=replica`).Error; err != nil {
							return err
						}
						if err := tx.Raw(`INSERT INTO vulnerability(target_id,url,vuln_type,severity,source) VALUES(?,?,'fixture','low','ai') RETURNING id`, target, "https://fixture.invalid/"+uuid.NewString()).Row().Scan(&risk); err != nil {
							return err
						}
						if err := tx.Raw(`INSERT INTO tianqiong_ai.findings(task_id,name,vulnclass,severity,status,summary,evidence) VALUES(?,'fixture','fixture','low','open','saved proof','saved proof') RETURNING id`, task.ID).Row().Scan(&finding); err != nil {
							return err
						}
						if err := tx.Exec(`INSERT INTO ai_finding_risk_link(finding_id,task_id,vulnerability_id) VALUES(?,?,?)`, finding, task.ID, risk).Error; err != nil {
							return err
						}
						for _, worker := range []string{"mainagent", "worker-1"} {
							if err := tx.Exec(`INSERT INTO tianqiong_ai.activity(exploration_id,kind,worker,tool,tool_use_id,detail,execution_id) VALUES(?,'tool_use',?,'fixture','call','output',?)`, task.ExplorationID, worker, task.ActiveRun).Error; err != nil {
								return err
							}
						}
						return tx.Exec(`INSERT INTO tianqiong_ai.main_sessions(exploration_id,seq) VALUES(?,0) ON CONFLICT DO NOTHING`, task.ExplorationID).Error
					}))
					mainFile := fmt.Sprintf("transcripts/exp%d-main.jsonl", task.ExplorationID)
					workerFile := fmt.Sprintf("transcripts/exp%d-worker-1.jsonl", task.ExplorationID)
					sharedFile := fmt.Sprintf("work/tasks/%d/shared", task.ID)
					put(mainFile)
					put(workerFile)
					put(sharedFile)
					path := fmt.Sprintf("/v1/workbenchConversations/%d?deleteVulnerabilities=%t", task.ID, remove)
					if kind == "task" {
						path = fmt.Sprintf("/v1/aiTasks/%d?deleteVulnerabilities=%t", task.ID, remove)
					}
					actor = other
					request(http.MethodDelete, path, "", 404)
					actor = owner
					result := request(http.MethodDelete, path, "", 200)
					if !bytes.Contains(result, []byte(`"ok":true`)) {
						t.Fatal(string(result))
					}
					request(http.MethodDelete, path, "", 200)
					if exists(mainFile) {
						t.Fatal("main transcript remains")
					}
					var main, workers, risks, findings int
					must(db.Raw(`SELECT count(*) FILTER(WHERE worker='mainagent'),count(*) FILTER(WHERE worker='worker-1') FROM tianqiong_ai.activity WHERE exploration_id=?`, task.ExplorationID).Row().Scan(&main, &workers))
					must(db.Raw(`SELECT count(*) FROM vulnerability WHERE id=?`, risk).Row().Scan(&risks))
					must(db.Raw(`SELECT count(*) FROM tianqiong_ai.findings WHERE id=?`, finding).Row().Scan(&findings))
					if main != 0 || (risks == 0) != remove || findings != 1 {
						t.Fatalf("history/choice/provenance: %d %d %d", main, risks, findings)
					}
					if _, err := facade.Conversation(ctx, owner, task.ID); err == nil {
						t.Fatal("deleted conversation remains visible")
					}
					if kind == "task_conversation" {
						if workers != 1 || !exists(workerFile) || !exists(sharedFile) {
							t.Fatal("chat deletion removed shared task history/files")
						}
						if _, err := repo.NewTaskStore(db).GetTask(ctx, owner, task.ID); err != nil {
							t.Fatal("chat deletion removed task", err)
						}
					} else if workers != 0 || exists(workerFile) || exists(sharedFile) {
						t.Fatal("task history/files remain")
					}
				})
			}
		}
	})
	t.Run("firmware task cleans extracted files and keeps source images", func(t *testing.T) {
		var org int
		must(db.Raw(`INSERT INTO organization(name) VALUES(?) RETURNING id`, uuid.NewString()).Row().Scan(&org))
		t.Setenv("SKYSHIELD_FIRMWARE_DATA_DIR", filepath.Join(root, "firmware"))
		f := firmwarewiring.NewFirmwareApplicationService(db, root)
		p, err := f.CreateProject(ctx, owner, firmwareapp.CreateProject{OrganizationID: org, DisplayName: "firmware cleanup"})
		must(err)
		im, err := f.Upload(ctx, owner, p.ID, "fixture.bin", bytes.NewReader([]byte("fixture image")))
		must(err)
		run, err := f.CreateRun(ctx, owner, p.ID, firmwareapp.CreateRun{ImageID: im.ID, RequestID: uuid.NewString(), Goal: "fixture", Conversation: true})
		must(err)
		task, err := repo.NewTaskStore(db).GetTask(ctx, owner, run.TaskID)
		must(err)
		proofID, riskID, fingerprint := uuid.NewString(), uuid.NewString(), strings.Repeat("b", 64)
		must(db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec(`SET LOCAL session_replication_role=replica`).Error; err != nil {
				return err
			}
			var finding int64
			if err := tx.Raw(`INSERT INTO tianqiong_ai.findings(task_id,name,vulnclass,severity,status,summary,evidence) VALUES(?,'firmware proof','fixture','low','open','proof','proof') RETURNING id`, task.ID).Row().Scan(&finding); err != nil {
				return err
			}
			if err := tx.Exec(`INSERT INTO firmware_evidence(id,run_id,tool,status,target_sha256,sha256,payload) VALUES(?,?,'fixture','complete',?,?,?)`, proofID, run.ID, im.SHA256, strings.Repeat("a", 64), []byte("saved firmware proof")).Error; err != nil {
				return err
			}
			data, _ := json.Marshal(map[string]any{"name": "firmware proof", "severity": "low", "evidenceIds": []string{proofID}})
			if err := tx.Exec(`INSERT INTO firmware_finding(run_id,graph_finding_id,fingerprint,data) VALUES(?,?,?,?::jsonb)`, run.ID, finding, fingerprint, string(data)).Error; err != nil {
				return err
			}
			return tx.Exec(`INSERT INTO firmware_vulnerability(id,image_id,fingerprint) VALUES(?,?,?)`, riskID, im.ID, fingerprint).Error
		}))
		path := filepath.Join(root, "firmware", "runs", run.ID, "unpacked")
		must(os.MkdirAll(path, 0700))
		must(os.WriteFile(filepath.Join(path, "generated"), []byte("generated"), 0600))
		_, err = service.Delete(ctx, owner, "task", strconv.FormatInt(run.TaskID, 10), false)
		must(err)
		if _, err = os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("firmware work directory remains", err)
		}
		if _, err = os.Stat(filepath.Join(root, "firmware", im.StorageKey)); err != nil {
			t.Fatal("source image removed", err)
		}
		retained, err := f.Store.Vulnerability(ctx, owner, riskID, "")
		must(err)
		if retained.DisplayName != "firmware proof" || len(retained.Evidence) != 1 {
			t.Fatalf("firmware vulnerability proof lost: %+v", retained)
		}

	})

}
