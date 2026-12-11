package repository

import (
	"context"
	"database/sql"

	app "github.com/yyhuni/lunafox/server/internal/modules/intranet/application"
	"gorm.io/gorm"
)

func saveHostSnapshot(tx *gorm.DB, project, host, hostname, os string, o app.Observation) error {
	return tx.Exec(`INSERT INTO intranet_host_snapshot(project_id,scan_id,host_id,hostname,operating_system,first_seen_at,last_seen_at)
 VALUES(?,?,?,?,?,?,?) ON CONFLICT(scan_id,host_id) DO UPDATE SET
 hostname=COALESCE(NULLIF(EXCLUDED.hostname,''),intranet_host_snapshot.hostname),
 operating_system=COALESCE(NULLIF(EXCLUDED.operating_system,''),intranet_host_snapshot.operating_system),
 first_seen_at=LEAST(intranet_host_snapshot.first_seen_at,EXCLUDED.first_seen_at),
 last_seen_at=GREATEST(intranet_host_snapshot.last_seen_at,EXCLUDED.last_seen_at)`, project, o.ScanID, host, hostname, os, o.ObservedAt, o.ObservedAt).Error
}

func saveServiceSnapshot(tx *gorm.DB, project, service, name, version, banner string, o app.Observation) error {
	return tx.Exec(`INSERT INTO intranet_service_snapshot(project_id,scan_id,service_id,service_name,version,banner,observation_id,first_seen_at,last_seen_at)
 VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(scan_id,service_id) DO UPDATE SET
 service_name=COALESCE(NULLIF(EXCLUDED.service_name,''),intranet_service_snapshot.service_name),
 version=CASE
   WHEN NULLIF(EXCLUDED.service_name,'') IS NOT NULL AND NULLIF(intranet_service_snapshot.service_name,'') IS NOT NULL
    AND lower(EXCLUDED.service_name)<>lower(intranet_service_snapshot.service_name) THEN EXCLUDED.version
   ELSE COALESCE(NULLIF(EXCLUDED.version,''),intranet_service_snapshot.version)
 END,
 banner=COALESCE(NULLIF(EXCLUDED.banner,''),intranet_service_snapshot.banner),
 observation_id=EXCLUDED.observation_id,
 first_seen_at=LEAST(intranet_service_snapshot.first_seen_at,EXCLUDED.first_seen_at),
 last_seen_at=GREATEST(intranet_service_snapshot.last_seen_at,EXCLUDED.last_seen_at)`, project, o.ScanID, service, name, version, banner, o.ID, o.ObservedAt, o.ObservedAt).Error
}

func inventoryHosts(tx *gorm.DB, id string, page, size int) ([]app.Host, int64, error) {
	out := []app.Host{}
	var count int64
	if e := tx.Raw(`SELECT count(*) FROM intranet_current_host WHERE project_id=?`, id).Scan(&count).Error; e != nil {
		return nil, 0, e
	}
	e := tx.Raw(`SELECT h.id::text,host(h.ip) AS ip,h.asset_id,h.hostname,h.operating_system,h.first_seen_at,h.last_seen_at,
 (SELECT count(*) FROM intranet_current_service s WHERE s.project_id=h.project_id AND s.ip=h.ip) AS service_count
 FROM intranet_current_host h WHERE project_id=? ORDER BY h.ip LIMIT ? OFFSET ?`, id, size, (page-1)*size).Scan(&out).Error
	return out, count, e
}

func inventoryServices(tx *gorm.DB, id string, page, size int) ([]app.Service, int64, error) {
	out := []app.Service{}
	var count int64
	if e := tx.Raw(`SELECT count(*) FROM intranet_current_service WHERE project_id=?`, id).Scan(&count).Error; e != nil {
		return nil, 0, e
	}
	e := tx.Raw(`SELECT id::text,host(ip) AS ip,port,protocol,asset_id,service_name,version,banner,
 COALESCE(observation_id::text,'') AS observation_id,last_seen_at
 FROM intranet_current_service WHERE project_id=? ORDER BY ip,port,protocol LIMIT ? OFFSET ?`, id, size, (page-1)*size).Scan(&out).Error
	return out, count, e
}

// Topology must read its project, hosts, services and provenance in one database
// snapshot, even when another scan completes between these queries.
func (s *Store) Inventory(ctx context.Context, user int, id string, hostLimit, serviceLimit int) (*app.Inventory, error) {
	out := &app.Inventory{}
	e := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var e error
		out.Project, e = project(tx, user, id, false, false)
		if e != nil {
			return e
		}
		var source app.InventorySource
		if e = tx.Raw(`SELECT id::text AS scan_id,finished_at FROM intranet_current_scan WHERE project_id=?`, id).Scan(&source).Error; e != nil {
			return e
		}
		if source.ScanID != "" {
			out.Source = &source
		}
		out.Hosts, out.HostCount, e = inventoryHosts(tx, id, 1, hostLimit)
		if e != nil {
			return e
		}
		out.Services, out.ServiceCount, e = inventoryServices(tx, id, 1, serviceLimit)
		return e
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return out, e
}

func (s *Store) Hosts(ctx context.Context, user int, id string, page, size int) ([]app.Host, int64, error) {
	out := []app.Host{}
	var count int64
	e := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, e := project(tx, user, id, false, false); e != nil {
			return e
		}
		var e error
		out, count, e = inventoryHosts(tx, id, page, size)
		return e
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return out, count, e
}

func (s *Store) Services(ctx context.Context, user int, id string, page, size int) ([]app.Service, int64, error) {
	out := []app.Service{}
	var count int64
	e := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, e := project(tx, user, id, false, false); e != nil {
			return e
		}
		var e error
		out, count, e = inventoryServices(tx, id, page, size)
		return e
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return out, count, e
}
