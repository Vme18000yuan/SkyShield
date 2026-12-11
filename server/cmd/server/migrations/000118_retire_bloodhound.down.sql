-- DESTRUCTIVE TEST TEARDOWN ONLY.
BEGIN;
ALTER TABLE public.intranet_scan DROP CONSTRAINT IF EXISTS intranet_scan_retired_directory;
-- Do not resume cancelled work or reactivate a removed adapter on rollback.
COMMIT;
