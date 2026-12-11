BEGIN;

-- Preserve historical directory scans, uploads, bindings and snapshots. Retire
-- outstanding jobs before preventing older clients from enqueueing more work.
UPDATE public.intranet_scan
SET status='cancelled', phase='BloodHound 功能已移除',
    diagnostic=concat_ws(E'\n', NULLIF(diagnostic,''), 'BloodHound 集成已停用，历史数据保留。'),
    finished_at=clock_timestamp(), lease_token=NULL, lease_until=NULL
WHERE mode='bloodhound' AND status IN ('queued','running','cancelling');

ALTER TABLE public.intranet_scan ADD CONSTRAINT intranet_scan_retired_directory
    CHECK (mode <> 'bloodhound' OR status NOT IN ('queued','running','cancelling'));

-- Recognize the installed adapter by its executable path, never just a display
-- name. Preserve user-managed MCP servers and the retired connection's secrets.
UPDATE public.ai_mcp_server
SET enabled=false, tools_cache='[]'::jsonb, updated_at=clock_timestamp()
WHERE transport='stdio'
  AND command ~ '(^|/)intranet-tools/(sources/bloodhound_mcp/\.venv/bin/python(3(\.[0-9]+)?)?|bloodhound-mcp)$';

DELETE FROM public.ai_mcp_server_agent AS binding
USING public.ai_mcp_server AS server
WHERE binding.server_id=server.id AND binding.tenant_id=server.tenant_id
  AND server.transport='stdio'
  AND server.command ~ '(^|/)intranet-tools/(sources/bloodhound_mcp/\.venv/bin/python(3(\.[0-9]+)?)?|bloodhound-mcp)$';

COMMIT;
