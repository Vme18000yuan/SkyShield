BEGIN;

-- Disabled connections still appear in AI Settings. Remove only the bundled
-- adapter identified by its executable path, regardless of its display name.
-- Existing foreign keys clear the obsolete project reference and cascade Agent
-- mappings; projects, directory snapshots and scan evidence remain intact.
DELETE FROM public.ai_mcp_server
WHERE transport='stdio'
  AND command ~ '(^|/)intranet-tools/(sources/bloodhound_mcp/\.venv/bin/python(3(\.[0-9]+)?)?|bloodhound-mcp)$';

COMMIT;
