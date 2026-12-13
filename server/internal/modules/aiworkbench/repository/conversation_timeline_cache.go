package repository

import (
	"slices"
	"sync"
	"time"

	assets "github.com/yyhuni/lunafox/server/internal/modules/assetregistry/application"
	"gorm.io/gorm"
)

type timelineKey struct {
	user              int
	conversation, run string
}

func (key timelineKey) params() []any {
	return []any{assets.DefaultTenantID, key.user, key.conversation, key.run}
}

// Activity rows are append-only except for marking tool starts and deleting
// records. Check the version in the same authorized snapshot as the page.
type timelineVersion struct {
	rows, last, started int64
}

type cachedTimeline struct {
	key     timelineKey
	version timelineVersion
	expires time.Time
	calls   []timelineMeta
}

type timelineCallCache struct {
	mu      sync.Mutex
	entries []cachedTimeline
}

func (c *timelineCallCache) get(key timelineKey, version timelineVersion) []timelineMeta {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	c.entries = slices.DeleteFunc(c.entries, func(row cachedTimeline) bool {
		return !now.Before(row.expires) || row.key == key && row.version != version
	})
	for _, row := range c.entries {
		if row.key == key {
			return row.calls
		}
	}
	return nil
}

func (c *timelineCallCache) put(key timelineKey, version timelineVersion, calls []timelineMeta) {
	const maxCalls = 16000
	if len(calls) <= timelinePageSize || len(calls) > maxCalls {
		return
	}
	row := cachedTimeline{key, version, time.Now().Add(2 * time.Minute), slices.Clone(calls)}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = slices.DeleteFunc(c.entries, func(old cachedTimeline) bool { return old.key == key })
	total := len(calls)
	for _, old := range c.entries {
		total += len(old.calls)
	}
	for len(c.entries) >= 8 || total > maxCalls {
		total -= len(c.entries[0].calls)
		c.entries = slices.Delete(c.entries, 0, 1)
	}
	c.entries = append(c.entries, row)
}

func (s *ConversationStore) timelineCalls(tx *gorm.DB, key timelineKey) ([]timelineMeta, error) {
	var version timelineVersion
	err := tx.Raw(`SELECT count(*), COALESCE(max(id),0), count(tool_started_at)
		FROM ai_conversation_activity WHERE tenant_id=? AND owner_user_id=? AND conversation_id=? AND run_id=?
		AND kind IN ('tool_use','tool_result','text')`, key.params()...).Row().Scan(&version.rows, &version.last, &version.started)
	if err != nil {
		return nil, err
	}
	if cached := s.timeline.get(key, version); cached != nil {
		// Receipts and review status are joined afresh and may modify this copy.
		return slices.Clone(cached), nil
	}
	calls, err := readStepMetadata(tx, key.params())
	if err != nil {
		return nil, err
	}
	markMeasuredOverlap(calls)
	s.timeline.put(key, version, calls)
	return calls, nil
}
