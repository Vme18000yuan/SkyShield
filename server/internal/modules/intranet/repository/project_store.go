package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/google/uuid"
	aiapp "github.com/yyhuni/lunafox/server/internal/modules/aiworkbench/application"
	assets "github.com/yyhuni/lunafox/server/internal/modules/assetregistry/application"
	app "github.com/yyhuni/lunafox/server/internal/modules/intranet/application"
	"gorm.io/gorm"
)

type Store struct {
	DB         *gorm.DB
	CreateTask func(context.Context, *gorm.DB, aiapp.CreateTaskInput) (*aiapp.Task, error)
}

const projectJoin = ` FROM public.intranet_project p JOIN public.organization o ON o.id=p.organization_id AND o.deleted_at IS NULL
 JOIN public.tenant_membership m ON m.tenant_id=p.tenant_id AND m.user_id=p.owner_user_id
 JOIN public.auth_user u ON u.id=m.user_id AND u.is_active JOIN public.tenant ten ON ten.id=m.tenant_id AND ten.status='active' `
const projectWhere = ` p.tenant_id=? AND p.owner_user_id=? AND p.deleted_at IS NULL `
const projectColumns = `p.id::text,p.display_name,p.description,p.organization_id,o.name AS organization_name,p.asset_id,p.owner_user_id,p.cidrs,p.target_inputs,
 COALESCE(p.inventory_ports,p.ports) AS ports,CASE WHEN p.inventory_ports IS NOT NULL THEN p.ports END AS base_ports,
 p.created_at,
 m.role IN ('admin','analyst') AS can_edit_scope,
 (SELECT count(*) FROM intranet_current_host h WHERE h.project_id=p.id) AS host_count,
 (SELECT count(*) FROM intranet_current_service h WHERE h.project_id=p.id) AS service_count,
 (SELECT count(*) FROM intranet_finding h WHERE h.project_id=p.id) AS finding_count,
 (SELECT count(*) FROM intranet_scan s WHERE s.project_id=p.id AND s.status IN ('queued','running','cancelling')) AS active_scan_count`

func project(tx *gorm.DB, user int, id string, write, lock bool) (*app.Project, error) {
	extra := ""
	if write {
		extra = " AND m.role IN ('admin','analyst')"
	}
	if lock {
		extra += " FOR UPDATE OF p FOR SHARE OF o,m,u,ten"
	}
	var out app.Project
	q := tx.Raw(`SELECT `+projectColumns+projectJoin+` WHERE `+projectWhere+` AND p.id=?`+extra, assets.DefaultTenantID, user, id).Scan(&out)
	if q.Error != nil {
		return nil, q.Error
	}
	if out.ID == "" {
		return nil, app.ErrNotFound
	}
	return &out, nil
}
func (s *Store) GetProject(ctx context.Context, user int, id string, write bool) (*app.Project, error) {
	return project(s.DB.WithContext(ctx), user, id, write, false)
}
func (s *Store) ListProjects(ctx context.Context, user, org, page, size int) ([]app.Project, int64, error) {
	out := []app.Project{}
	var total int64
	args := []any{assets.DefaultTenantID, user, org, org}
	where := projectWhere + ` AND (?=0 OR p.organization_id=?)`
	if e := s.DB.WithContext(ctx).Raw(`SELECT count(*)`+projectJoin+` WHERE `+where, args...).Scan(&total).Error; e != nil {
		return nil, 0, e
	}
	e := s.DB.WithContext(ctx).Raw(`SELECT `+projectColumns+projectJoin+` WHERE `+where+` ORDER BY p.created_at DESC,p.id LIMIT ? OFFSET ?`, append(args, size, (page-1)*size)...).Scan(&out).Error
	return out, total, e
}

// The existing ports column remains the bounded grant. A wider inventory is
// stored separately, including after a later edit narrows that inventory.
func storedProjectPorts(current *app.Project, selected []int) (base, inventory json.RawMessage) {
	configured, _ := json.Marshal(selected)
	if current != nil && len(current.BasePorts) != 0 {
		return current.BasePorts, configured
	}
	if len(selected) <= app.MaxTaskPorts {
		return configured, nil
	}
	if current != nil {
		return current.Ports, configured
	}
	base, _ = json.Marshal(app.DefaultTaskPorts())
	return base, configured
}

func (s *Store) CreateProject(ctx context.Context, user int, in app.CreateProject) (*app.Project, error) {
	id := uuid.NewString()
	e := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var role string
		e := tx.Raw(`SELECT m.role FROM tenant_membership m JOIN auth_user u ON u.id=m.user_id AND u.is_active JOIN tenant t ON t.id=m.tenant_id AND t.status='active' WHERE m.tenant_id=? AND m.user_id=? FOR SHARE OF m,u,t`, assets.DefaultTenantID, user).Row().Scan(&role)
		if errors.Is(e, sql.ErrNoRows) {
			return app.ErrForbidden
		}
		if e != nil {
			return e
		}
		if role != "admin" && role != "analyst" {
			return app.ErrForbidden
		}
		var org int
		e = tx.Raw(`SELECT id FROM organization WHERE id=? AND deleted_at IS NULL FOR SHARE`, in.OrganizationID).Row().Scan(&org)
		if errors.Is(e, sql.ErrNoRows) {
			return app.ErrNotFound
		}
		if e != nil {
			return e
		}
		var asset int64
		if e = tx.Raw(`SELECT tq_register_asset_v2(?,'app',?,?,NULL,NULL,clock_timestamp())`, assets.DefaultTenantID, "workbench:internal_pentest:"+id, in.DisplayName).Row().Scan(&asset); e != nil {
			return e
		}
		cidrs, _ := json.Marshal(in.CIDRs)
		var targetInputs json.RawMessage
		if in.TargetInputs != nil {
			targetInputs, _ = json.Marshal(in.TargetInputs)
		}
		ports, inventory := storedProjectPorts(nil, in.Ports)
		if e = tx.Exec(`INSERT INTO intranet_project(id,tenant_id,owner_user_id,organization_id,asset_id,display_name,description,cidrs,target_inputs,ports,inventory_ports) VALUES(?,?,?,?,?,?,?,?::jsonb,NULLIF(?,'')::jsonb,?::jsonb,NULLIF(?,'')::jsonb)`, id, assets.DefaultTenantID, user, org, asset, in.DisplayName, in.Description, string(cidrs), string(targetInputs), string(ports), string(inventory)).Error; e != nil {
			return e
		}
		payload, _ := json.Marshal(map[string]any{"type": "app", "appName": in.DisplayName, "description": in.Description, "workbenchKind": app.Kind, "networkProjectId": id, "organizationId": org})
		return tx.Exec(`INSERT INTO asset_observation(tenant_id,asset_id,organization_id,created_by,origin,source_key,request_fingerprint,payload) VALUES(?,?,?,?,'manual',?,?,?::jsonb)`, assets.DefaultTenantID, asset, org, user, "intranet-project:"+id, id, string(payload)).Error
	})
	if e != nil {
		return nil, e
	}
	return s.GetProject(ctx, user, id, false)
}

func (s *Store) UpdateProjectScope(ctx context.Context, user int, id string, in app.UpdateProjectScope) (*app.Project, error) {
	var out *app.Project
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		p, err := project(tx, user, id, true, true)
		if err != nil {
			return err
		}
		current := p.Scope()
		currentSettings := p.Settings()
		settings := currentSettings
		if in.Settings != nil {
			settings = *in.Settings
		}
		targetsChanged := in.TargetInputs != nil && !slices.Equal(p.ConfiguredTargets(), in.TargetInputs)
		scopeChanged := !current.Equal(in.ProjectScope) || targetsChanged
		if !scopeChanged && settings == currentSettings {
			out = p
			return nil
		}
		if !current.Equal(in.Previous) || (in.PreviousSettings != nil && *in.PreviousSettings != currentSettings) ||
			(in.PreviousTargetInputs != nil && !slices.Equal(p.ConfiguredTargets(), in.PreviousTargetInputs)) {
			return app.ErrScopeChanged
		}
		if scopeChanged {
			if err := requireIdleProject(tx, id); err != nil {
				return err
			}
		}
		cidrs, _ := json.Marshal(in.CIDRs)
		targetInputs := p.TargetInputs
		if in.TargetInputs != nil {
			targetInputs, _ = json.Marshal(in.TargetInputs)
		} else if !slices.Equal(current.CIDRs, in.CIDRs) {
			targetInputs = nil
		}
		ports, inventory := storedProjectPorts(p, in.Ports)
		if err := tx.Exec(`UPDATE intranet_project SET cidrs=?::jsonb,target_inputs=NULLIF(?,'')::jsonb,ports=?::jsonb,inventory_ports=NULLIF(?,'')::jsonb,description=? WHERE id=?`,
			string(cidrs), string(targetInputs), string(ports), string(inventory), settings.Description, id).Error; err != nil {
			return err
		}
		out, err = project(tx, user, id, false, false)
		return err
	})
	return out, err
}

// The caller holds the project lock. Lock its tasks as well to serialize
// changes with task queueing and chat execution leases.
func requireIdleProject(tx *gorm.DB, id string) error {
	if err := expireScans(tx, id); err != nil {
		return err
	}
	var tasks []int64
	if err := tx.Raw(`SELECT t.id FROM ai_task t JOIN intranet_run r ON r.task_id=t.id WHERE r.project_id=? ORDER BY t.id FOR UPDATE OF t`, id).Scan(&tasks).Error; err != nil {
		return err
	}
	var busy bool
	if err := tx.Raw(`SELECT EXISTS(SELECT 1 FROM intranet_scan WHERE project_id=? AND status IN ('queued','running','cancelling')) OR EXISTS(SELECT 1 FROM ai_task t JOIN intranet_run r ON r.task_id=t.id WHERE r.project_id=? AND (t.queued OR t.lease_until>clock_timestamp() OR EXISTS(SELECT 1 FROM ai_task_main_chat_run c WHERE c.task_id=t.id AND c.lease_until>clock_timestamp())))`, id, id).Scan(&busy).Error; err != nil {
		return err
	}
	if busy {
		return app.ErrBusy
	}
	return nil
}

func (s *Store) DeleteProject(ctx context.Context, user int, id string) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, e := project(tx, user, id, true, true); e != nil {
			return e
		}
		if e := requireIdleProject(tx, id); e != nil {
			return e
		}
		if e := tx.Exec(`UPDATE ai_task SET deleted_at=clock_timestamp(),queued=false WHERE id IN(SELECT task_id FROM intranet_run WHERE project_id=?)`, id).Error; e != nil {
			return e
		}
		return tx.Exec(`UPDATE intranet_project SET deleted_at=clock_timestamp() WHERE id=?`, id).Error
	})
}

func (s *Store) Overview(ctx context.Context, user, org int, id string) (app.Overview, error) {
	out := app.Overview{Types: []app.FindingTypeCount{}}
	e := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if id != "" {
			if _, e := project(tx, user, id, false, false); e != nil {
				return e
			}
		}
		// Use the same owned project scope and read snapshot for totals and both
		// distributions. intranet_finding already deduplicates project/fingerprint.
		scope := `WITH projects AS(SELECT p.id` + projectJoin + ` WHERE ` + projectWhere + ` AND (?=0 OR p.organization_id=?) AND (?='' OR p.id::text=?)),
 findings AS(SELECT COALESCE(NULLIF(btrim(f.vulnclass),''),'未分类') AS vulnclass,
 CASE WHEN f.severity IN ('critical','high','medium','low','info') THEN f.severity ELSE 'unknown' END AS severity
 FROM intranet_finding f JOIN projects p ON p.id=f.project_id), scans AS(SELECT s.* FROM intranet_scan s JOIN projects p ON p.id=s.project_id) `
		q := scope + `
 SELECT (SELECT count(*) FROM projects) AS project_count,(SELECT count(*) FROM intranet_current_host h JOIN projects p ON p.id=h.project_id) AS host_count,
 (SELECT count(*) FROM intranet_current_service h JOIN projects p ON p.id=h.project_id) AS service_count,
 (SELECT count(*) FROM scans WHERE status IN('queued','running','cancelling')) AS running_scans,
 (SELECT count(*) FROM scans WHERE status='succeeded') AS completed_scans,(SELECT count(*) FROM scans WHERE status IN('failed','partial')) AS failed_scans,
 count(*) AS finding_count,count(DISTINCT vulnclass) AS type_count,
 count(*) FILTER(WHERE severity='critical') AS critical,count(*) FILTER(WHERE severity='high') AS high,count(*) FILTER(WHERE severity='medium') AS medium,count(*) FILTER(WHERE severity='low') AS low,
 count(*) FILTER(WHERE severity='info') AS info,count(*) FILTER(WHERE severity='unknown') AS unknown FROM findings`
		args := []any{assets.DefaultTenantID, user, org, org, id, id}
		if err := tx.Raw(q, args...).Scan(&out).Error; err != nil {
			return err
		}
		return tx.Raw(scope+`SELECT vulnclass,count(*) AS count FROM findings GROUP BY vulnclass ORDER BY count DESC,vulnclass`, args...).Scan(&out.Types).Error
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return out, e
}
func (s *Store) Findings(ctx context.Context, user int, id string, page, size int) ([]app.Finding, int64, error) {
	if _, e := s.GetProject(ctx, user, id, false); e != nil {
		return nil, 0, e
	}
	out := []app.Finding{}
	var count int64
	e := s.DB.WithContext(ctx).Raw(`SELECT count(*) FROM intranet_finding WHERE project_id=?`, id).Scan(&count).Error
	if e != nil {
		return nil, 0, e
	}
	e = s.DB.WithContext(ctx).Raw(`SELECT id::text,display_name,severity,vulnclass,summary,recommendation,source,observation_id::text,vulnerability_id,created_at FROM intranet_finding WHERE project_id=? ORDER BY created_at DESC,id LIMIT ? OFFSET ?`, id, size, (page-1)*size).Scan(&out).Error
	return out, count, e
}
func (s *Store) Observations(ctx context.Context, user int, id, scan string, page, size int) ([]app.Observation, int64, error) {
	if _, e := s.GetProject(ctx, user, id, false); e != nil {
		return nil, 0, e
	}
	out := []app.Observation{}
	var count int64
	where := ` FROM intranet_observation WHERE project_id=? AND (?='' OR scan_id::text=?)`
	e := s.DB.WithContext(ctx).Raw(`SELECT count(*)`+where, id, scan, scan).Scan(&count).Error
	if e != nil {
		return nil, 0, e
	}
	e = s.DB.WithContext(ctx).Raw(`SELECT id::text,scan_id::text,host(ip) AS ip,port,kind,status,details,observed_at`+where+` ORDER BY observed_at DESC,id LIMIT ? OFFSET ?`, id, scan, scan, size, (page-1)*size).Scan(&out).Error
	return out, count, e
}
