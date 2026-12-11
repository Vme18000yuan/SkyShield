-- DESTRUCTIVE TEST TEARDOWN ONLY.
BEGIN;

-- Refuse rollback if several pending projects share a connection; retain data.
DROP INDEX public.intranet_project_domain;
CREATE UNIQUE INDEX intranet_project_domain
ON public.intranet_project(bloodhound_mcp_id, domain_sid)
WHERE bloodhound_mcp_id IS NOT NULL AND deleted_at IS NULL;

COMMIT;
