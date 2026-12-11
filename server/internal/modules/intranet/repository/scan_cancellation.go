package repository

import (
	"context"

	app "github.com/yyhuni/lunafox/server/internal/modules/intranet/application"
	"gorm.io/gorm"
)

// Reconcile abandoned leases independently of the serial scanner. An unrelated
// long-running scan must not keep an already stopped project busy indefinitely.
func expireScans(tx *gorm.DB, projectID string) error {
	return tx.Exec(`UPDATE intranet_scan SET
 status=CASE WHEN status='cancelling' THEN 'cancelled' WHEN observation_count>0 THEN 'partial' ELSE 'failed' END,
 phase=CASE WHEN status='cancelling' THEN '已取消' ELSE '执行中断' END,
 input_payload=NULL,diagnostic='执行进程中断或租约失效，已保存的历史结果仍可查看。',
 finished_at=clock_timestamp(),lease_token=NULL,lease_until=NULL
 WHERE status IN ('running','cancelling') AND (lease_token IS NULL OR lease_until IS NULL OR lease_until<=clock_timestamp())
 AND (?='' OR project_id::text=?)`, projectID, projectID).Error
}

func (s *Store) ExpireScans(ctx context.Context) error {
	return expireScans(s.DB.WithContext(ctx), "")
}

func cancelScans(tx *gorm.DB, projectID, scanID string) (int64, error) {
	q := tx.Exec(`WITH requested AS (
 SELECT id,(status='queued' OR lease_token IS NULL OR lease_until IS NULL OR lease_until<=clock_timestamp()) AS finished
 FROM intranet_scan WHERE project_id=? AND (?='' OR id::text=?)
 AND status IN ('queued','running','cancelling') FOR UPDATE
 ) UPDATE intranet_scan s SET
 status=CASE WHEN r.finished THEN 'cancelled' ELSE 'cancelling' END,
 phase=CASE WHEN r.finished THEN '已取消' ELSE '正在停止，等待执行器退出' END,
 input_payload=NULL,
 finished_at=CASE WHEN r.finished THEN clock_timestamp() ELSE s.finished_at END,
 lease_token=CASE WHEN r.finished THEN NULL ELSE s.lease_token END,
 lease_until=CASE WHEN r.finished THEN NULL ELSE s.lease_until END
 FROM requested r WHERE s.id=r.id`, projectID, scanID, scanID)
	return q.RowsAffected, q.Error
}

func (s *Store) CancelScan(ctx context.Context, user int, projectID, id string) (*app.Scan, error) {
	e := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, e := project(tx, user, projectID, true, true); e != nil {
			return e
		}
		var found string
		if e := tx.Raw(`SELECT id::text FROM intranet_scan WHERE id=? AND project_id=? FOR UPDATE`, id, projectID).Scan(&found).Error; e != nil {
			return e
		}
		if found == "" {
			return app.ErrNotFound
		}
		_, e := cancelScans(tx, projectID, id)
		return e
	})
	if e != nil {
		return nil, e
	}
	return s.GetScan(ctx, user, projectID, id)
}

func (s *Store) CancelScans(ctx context.Context, user int, projectID string) (int64, error) {
	var count int64
	e := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, e := project(tx, user, projectID, true, true); e != nil {
			return e
		}
		var e error
		count, e = cancelScans(tx, projectID, "")
		return e
	})
	return count, e
}
