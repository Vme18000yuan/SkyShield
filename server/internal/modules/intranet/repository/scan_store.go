package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	assets "github.com/yyhuni/lunafox/server/internal/modules/assetregistry/application"
	app "github.com/yyhuni/lunafox/server/internal/modules/intranet/application"
	"gorm.io/gorm"
	"strings"
	"time"
)

const scanColumns = `s.id::text,s.project_id::text,s.task_id,COALESCE(s.execution_id::text,'') AS execution_id,s.request_id::text,s.request_hash,s.input_filename,s.input_digest,s.mode,s.targets,s.ports,s.options,s.status,s.phase,s.engine_version,s.diagnostic,s.observation_count,s.finding_count,COALESCE(s.lease_token::text,'') AS lease_token,s.created_at,s.started_at,s.finished_at`

func digest(value any) string {
	raw, _ := json.Marshal(value)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func (s *Store) CreateScan(ctx context.Context, user int, validatedProject app.Project, in app.CreateScan) (*app.Scan, error) {
	if in.Mode != "discovery" && in.Mode != "assessment" {
		return nil, app.ErrInvalid
	}
	id := validatedProject.ID
	var out app.Scan
	e := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		p, e := project(tx, user, id, true, true)
		if e != nil {
			return e
		}
		if in.TaskID != nil {
			if e := liveTask(tx, user, id, *in.TaskID, in.ExecutionID); e != nil {
				return e
			}
		}
		options, e := json.Marshal(in.Options)
		if e != nil {
			return e
		}
		var hashOptions json.RawMessage
		if string(options) != "{}" {
			hashOptions = options
		}
		hash := digest(struct {
			Mode                     string
			Targets                  []string
			Ports                    []int
			TaskID                   *int64
			ExecutionID, InputDigest string
			Options                  json.RawMessage `json:",omitempty"`
		}{in.Mode, in.Targets, in.Ports, in.TaskID, in.ExecutionID, "", hashOptions})
		q := tx.Raw(`SELECT `+scanColumns+` FROM intranet_scan s WHERE project_id=? AND request_id=?`, id, in.RequestID).Scan(&out)
		if q.Error != nil {
			return q.Error
		}
		if out.ID != "" {
			if hash != out.RequestHash {
				return app.ErrConflict
			}
			return nil
		}
		// The user can edit the project while the facade is checking tool readiness.
		if !validatedProject.Scope().Equal(p.Scope()) {
			return app.ErrScopeChanged
		}
		if len(in.Ports) == 0 {
			return app.ErrInvalid
		}
		if _, e := p.ScanPorts(in.Mode, in.TaskID, in.Ports); e != nil {
			return e
		}
		var count int64
		if e := tx.Raw(`SELECT count(*) FROM intranet_scan WHERE project_id=? AND status IN('queued','running','cancelling')`, id).Scan(&count).Error; e != nil {
			return e
		}
		if count >= 3 {
			return app.ErrBusy
		}
		targets, _ := json.Marshal(in.Targets)
		ports, _ := json.Marshal(in.Ports)
		scan := uuid.NewString()
		if e := tx.Exec(`INSERT INTO intranet_scan(id,project_id,task_id,execution_id,request_id,request_hash,mode,targets,ports,options) VALUES(?,?,?,NULLIF(?,'')::uuid,?,?,?,?::jsonb,?::jsonb,?::jsonb)`, scan, id, in.TaskID, in.ExecutionID, in.RequestID, hash, in.Mode, string(targets), string(ports), string(options)).Error; e != nil {
			return e
		}
		return tx.Raw(`SELECT `+scanColumns+` FROM intranet_scan s WHERE id=?`, scan).Scan(&out).Error
	})
	return &out, e
}
func (s *Store) Scans(ctx context.Context, user int, id string, page, size int) ([]app.Scan, int64, error) {
	if _, e := s.GetProject(ctx, user, id, false); e != nil {
		return nil, 0, e
	}
	out := []app.Scan{}
	var count int64
	e := s.DB.WithContext(ctx).Raw(`SELECT count(*) FROM intranet_scan WHERE project_id=?`, id).Scan(&count).Error
	if e != nil {
		return nil, 0, e
	}
	e = s.DB.WithContext(ctx).Raw(`SELECT `+scanColumns+` FROM intranet_scan s WHERE project_id=? ORDER BY created_at DESC,id LIMIT ? OFFSET ?`, id, size, (page-1)*size).Scan(&out).Error
	return out, count, e
}
func (s *Store) GetScan(ctx context.Context, user int, projectID, id string) (*app.Scan, error) {
	if _, e := s.GetProject(ctx, user, projectID, false); e != nil {
		return nil, e
	}
	var out app.Scan
	e := s.DB.WithContext(ctx).Raw(`SELECT `+scanColumns+` FROM intranet_scan s WHERE project_id=? AND id=?`, projectID, id).Scan(&out).Error
	if e != nil {
		return nil, e
	}
	if out.ID == "" {
		return nil, app.ErrNotFound
	}
	return &out, nil
}
func (s *Store) ClaimScan(ctx context.Context) (*app.Scan, *app.Project, error) {
	var out app.Scan
	var p *app.Project
	e := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if e := expireScans(tx, ""); e != nil {
			return e
		}
		// A revoked owner or stopped AI turn must not leave permanent queued work.
		if e := tx.Exec(`UPDATE intranet_scan s SET status='cancelled',phase='任务权限或关联执行已失效',input_payload=NULL,finished_at=clock_timestamp() WHERE status='queued' AND (NOT EXISTS(SELECT 1` + projectJoin + ` WHERE p.id=s.project_id AND p.deleted_at IS NULL AND m.role IN('admin','analyst')) OR (s.task_id IS NOT NULL AND NOT tianqiong_ai.task_run_live(s.task_id,(SELECT owner_user_id FROM intranet_project WHERE id=s.project_id),s.execution_id)))`).Error; e != nil {
			return e
		}
		token := uuid.NewString()
		q := tx.Raw(`WITH candidate AS(SELECT s.id FROM intranet_scan s WHERE s.status='queued' AND s.mode IN ('discovery','assessment') ORDER BY s.created_at,s.id FOR UPDATE SKIP LOCKED LIMIT 1) UPDATE intranet_scan s SET status='running',phase='准备执行',started_at=clock_timestamp(),lease_token=?::uuid,lease_until=clock_timestamp()+interval '90 seconds' FROM candidate c WHERE s.id=c.id RETURNING `+scanColumns, token).Scan(&out)
		if q.Error != nil {
			return q.Error
		}
		if out.ID == "" {
			return nil
		}
		var user int
		if e := tx.Raw(`SELECT owner_user_id FROM intranet_project WHERE id=?`, out.ProjectID).Scan(&user).Error; e != nil {
			return e
		}
		var e error
		p, e = project(tx, user, out.ProjectID, true, false)
		return e
	})
	if e != nil || out.ID == "" {
		return nil, nil, e
	}
	if out.Mode != "discovery" || out.TaskID != nil {
		*p = p.ForTask()
	}
	return &out, p, nil
}
func (s *Store) RenewScan(ctx context.Context, scan app.Scan, phase string) (bool, error) {
	q := s.DB.WithContext(ctx).Exec(`UPDATE intranet_scan s SET phase=?,lease_until=clock_timestamp()+interval '90 seconds' WHERE s.id=? AND s.lease_token=?::uuid AND s.status='running' AND s.lease_until>clock_timestamp() AND EXISTS(SELECT 1`+projectJoin+` WHERE p.id=s.project_id AND p.deleted_at IS NULL AND m.role IN('admin','analyst') AND (s.task_id IS NULL OR tianqiong_ai.task_run_live(s.task_id,p.owner_user_id,s.execution_id)))`, phase, scan.ID, scan.LeaseToken)
	return q.RowsAffected == 1, q.Error
}
func (s *Store) FinishScan(ctx context.Context, scan app.Scan, out app.ScanOutput, scanErr error) error {
	// Bound each transaction so cancellation and other project operations can
	// acquire the project lock between batches. Every batch rechecks the lease
	// and task authority; already committed evidence survives an interrupted save.
	for offset := 0; ; offset += 200 {
		end := min(offset+200, len(out.Observations))
		part := out
		part.Observations = out.Observations[offset:end]
		last := end == len(out.Observations)
		done, e := s.finishScanBatch(ctx, scan, part, scanErr, last)
		if e != nil || done {
			return e
		}
	}
}

func (s *Store) finishScanBatch(ctx context.Context, scan app.Scan, out app.ScanOutput, scanErr error, last bool) (bool, error) {
	finished := false
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var owner int
		if e := tx.Raw(`SELECT owner_user_id FROM intranet_project WHERE id=?`, scan.ProjectID).Scan(&owner).Error; e != nil {
			return e
		}
		p, e := project(tx, owner, scan.ProjectID, true, true)
		if e != nil {
			return e
		}
		var current app.Scan
		if e = tx.Raw(`SELECT `+scanColumns+` FROM intranet_scan s WHERE s.id=? AND s.lease_token=?::uuid AND s.lease_until>clock_timestamp() AND s.status IN('running','cancelling') FOR UPDATE`, scan.ID, scan.LeaseToken).Scan(&current).Error; e != nil {
			return e
		}
		if current.ID == "" {
			return app.ErrConflict
		}
		status := "succeeded"
		diagnostic := out.Diagnostic
		if current.Status == "cancelling" || errors.Is(scanErr, context.Canceled) {
			status = "cancelled"
			out.Observations = nil
		}
		if scan.TaskID != nil {
			if e = liveTask(tx, owner, p.ID, *scan.TaskID, scan.ExecutionID); e != nil {
				status = "cancelled"
				out.Observations = nil
				diagnostic = "关联 AI 执行已停止"
			}
		}
		if status != "cancelled" && (scanErr != nil || out.Incomplete) {
			status = "partial"
			if len(out.Observations) == 0 && current.ObservationCount == 0 {
				status = "failed"
			}
			if scanErr != nil {
				diagnostic = strings.TrimSpace(diagnostic + "\n" + scanErr.Error())
			}
		}
		var projectScope, selectedScope *app.TargetScope
		selectedPorts := make(map[int]bool)
		if len(out.Observations) > 0 {
			projectScope, e = app.NewTargetScope(p.Networks())
			if e != nil {
				return e
			}
			var targets []string
			if e = json.Unmarshal(scan.Targets, &targets); e != nil {
				return e
			}
			selectedScope, e = app.NewTargetScope(targets)
			if e != nil {
				return e
			}
			var ports []int
			if e = json.Unmarshal(scan.Ports, &ports); e != nil {
				return e
			}
			for _, port := range ports {
				selectedPorts[port] = true
			}
		}
		for _, item := range out.Observations {
			if !projectScope.ContainsIP(item.IP) || item.Port < 0 || item.Port > 65535 || !json.Valid(item.Details) {
				return fmt.Errorf("result outside immutable network scope")
			}
			if item.Port > 0 && !selectedPorts[item.Port] {
				return fmt.Errorf("result outside selected port scope")
			}
			if !selectedScope.ContainsIP(item.IP) {
				return fmt.Errorf("result outside selected targets")
			}
			observationID := uuid.NewString()
			fp := digest(struct {
				IP           string
				Port         int
				Kind, Status string
				Details      json.RawMessage
			}{item.IP, item.Port, item.Kind, item.Status, item.Details})
			if item.ObservedAt.IsZero() || item.ObservedAt.After(time.Now().Add(time.Minute)) {
				item.ObservedAt = time.Now().UTC()
			}
			q := tx.Exec(`INSERT INTO intranet_observation(id,project_id,scan_id,fingerprint,ip,port,kind,status,details,observed_at) VALUES(?,?,?,?,?::inet,?,?,?,?::jsonb,?) ON CONFLICT(scan_id,fingerprint) DO NOTHING`, observationID, p.ID, scan.ID, fp, item.IP, item.Port, item.Kind, item.Status, string(item.Details), item.ObservedAt)
			if q.Error != nil {
				return q.Error
			}
			if q.RowsAffected == 0 {
				continue
			}
			item.ID = observationID
			item.ScanID = scan.ID
			if e = saveObservation(tx, *p, item); e != nil {
				return e
			}
			if item.Kind == "VULN" {
				var details map[string]any
				_ = json.Unmarshal(item.Details, &details)
				name := detailString(details, "vulnerability", "vulnerability_name", "vuln_name", "vulnerability_type", "name", "type")
				if name == "" {
					name = "服务安全配置风险"
				}
				severity := strings.ToLower(detailString(details, "severity"))
				switch severity {
				case "critical", "high", "medium", "low", "info":
				default:
					severity = "medium"
				}
				class := detailString(details, "cve", "vuln_type", "vulnerability_type", "type")
				if class == "" {
					class = "服务安全配置"
				}
				if e = tx.Exec(`SELECT tq_save_intranet_finding(?,?,?,?,?,?,?,?,NULL)`, p.ID, observationID, name, severity, class, item.Status, "核对服务配置与版本，限制访问并按供应商建议修复。", "fscan").Error; e != nil {
					return e
				}
			}
		}
		if len(diagnostic) > 16384 {
			diagnostic = string([]rune(diagnostic)[:min(len([]rune(diagnostic)), 8192)])
		}
		finished = last || status == "cancelled"
		counts := `observation_count=(SELECT count(*) FROM intranet_observation WHERE scan_id=?),finding_count=(SELECT count(*) FROM intranet_observation WHERE scan_id=? AND kind='VULN')`
		if !finished {
			return tx.Exec(`UPDATE intranet_scan SET phase='保存结果',engine_version=?,`+counts+`,lease_until=clock_timestamp()+interval '90 seconds' WHERE id=? AND lease_token=?::uuid`, out.EngineVersion, scan.ID, scan.ID, scan.ID, scan.LeaseToken).Error
		}
		return tx.Exec(`UPDATE intranet_scan SET status=?,phase='执行结束',input_payload=NULL,engine_version=?,diagnostic=?,`+counts+`,finished_at=clock_timestamp(),lease_token=NULL,lease_until=NULL WHERE id=? AND lease_token=?::uuid`, status, out.EngineVersion, diagnostic, scan.ID, scan.ID, scan.ID, scan.LeaseToken).Error
	})
	return finished, err
}
func detailString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return string([]rune(v)[:min(len([]rune(v)), 2000)])
		}
	}
	return ""
}

func saveObservation(tx *gorm.DB, p app.Project, o app.Observation) error {
	var details map[string]any
	_ = json.Unmarshal(o.Details, &details)
	register := func(kind, label string, port int, payload map[string]any) (int64, error) {
		identity, _ := json.Marshal([]any{"intranet", p.ID, kind, o.IP, port, "tcp"})
		var asset int64
		if e := tx.Raw(`SELECT tq_register_asset_v2(?,?,?,?,NULL,NULL,?)`, assets.DefaultTenantID, kind, string(identity), label, o.ObservedAt).Row().Scan(&asset); e != nil {
			return 0, e
		}
		payload["networkProjectId"], payload["organizationId"], payload["workbenchKind"] = p.ID, p.OrganizationID, app.Kind
		raw, _ := json.Marshal(payload)
		key := fmt.Sprintf("intranet:%s:%s:%s:%d", p.ID, kind, o.IP, port)
		e := tx.Exec(`INSERT INTO asset_observation(tenant_id,asset_id,organization_id,created_by,origin,source_key,request_fingerprint,payload,observed_at) VALUES(?,?,?,?,'import',?,?,?::jsonb,?) ON CONFLICT(tenant_id,origin,source_key) DO UPDATE SET payload=EXCLUDED.payload,request_fingerprint=EXCLUDED.request_fingerprint,observed_at=EXCLUDED.observed_at`, assets.DefaultTenantID, asset, p.OrganizationID, p.OwnerUserID, key, digest(payload), string(raw), o.ObservedAt).Error
		return asset, e
	}
	asset, e := register("ip", o.IP, 0, map[string]any{"type": "ip", "ip": o.IP})
	if e != nil {
		return e
	}
	var hostID string
	hostname, os := detailString(details, "hostname", "computer_name"), detailString(details, "os", "os_version", "operating_system")
	if e = tx.Raw(`INSERT INTO intranet_host(id,project_id,ip,asset_id,hostname,operating_system,first_seen_at,last_seen_at) VALUES(?,?,?::inet,?,?,?,?,?) ON CONFLICT(project_id,ip) DO UPDATE SET hostname=COALESCE(NULLIF(EXCLUDED.hostname,''),intranet_host.hostname),operating_system=COALESCE(NULLIF(EXCLUDED.operating_system,''),intranet_host.operating_system),last_seen_at=GREATEST(intranet_host.last_seen_at,EXCLUDED.last_seen_at) RETURNING id::text`, uuid.NewString(), p.ID, o.IP, asset, hostname, os, o.ObservedAt, o.ObservedAt).Row().Scan(&hostID); e != nil {
		return e
	}
	if e = saveHostSnapshot(tx, p.ID, hostID, hostname, os, o); e != nil {
		return e
	}
	if o.Port == 0 {
		return nil
	}
	name, version, banner := serviceIdentity(details)
	serviceAsset, e := register("service", fmt.Sprintf("%s:%d", o.IP, o.Port), o.Port, map[string]any{"type": "service", "serviceIp": o.IP, "port": o.Port, "proto": "tcp", "serviceName": name, "description": banner})
	if e != nil {
		return e
	}
	var serviceID string
	if e = tx.Raw(`
INSERT INTO intranet_service(id,project_id,ip,port,asset_id,service_name,version,banner,observation_id,first_seen_at,last_seen_at)
VALUES(?,?,?::inet,?,?,?,?,?,?,?,?)
ON CONFLICT(project_id,ip,port,protocol) DO UPDATE SET
 service_name=COALESCE(NULLIF(EXCLUDED.service_name,''),intranet_service.service_name),
 version=CASE
   WHEN NULLIF(EXCLUDED.service_name,'') IS NOT NULL
    AND NULLIF(intranet_service.service_name,'') IS NOT NULL
    AND lower(EXCLUDED.service_name)<>lower(intranet_service.service_name)
   THEN EXCLUDED.version
   ELSE COALESCE(NULLIF(EXCLUDED.version,''),intranet_service.version)
 END,
 banner=COALESCE(NULLIF(EXCLUDED.banner,''),intranet_service.banner),
 observation_id=EXCLUDED.observation_id,
 last_seen_at=GREATEST(intranet_service.last_seen_at,EXCLUDED.last_seen_at)
 RETURNING id::text`, uuid.NewString(), p.ID, o.IP, o.Port, serviceAsset, name, version, banner, o.ID, o.ObservedAt, o.ObservedAt).Row().Scan(&serviceID); e != nil {
		return e
	}
	return saveServiceSnapshot(tx, p.ID, serviceID, name, version, banner, o)
}
