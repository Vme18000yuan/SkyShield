BEGIN;

-- An unconfirmed domain does not reserve a connection's domain identity.
DROP INDEX public.intranet_project_domain;
CREATE UNIQUE INDEX intranet_project_domain
ON public.intranet_project(bloodhound_mcp_id, domain_sid)
WHERE bloodhound_mcp_id IS NOT NULL AND domain_sid <> '' AND deleted_at IS NULL;

COMMIT;
