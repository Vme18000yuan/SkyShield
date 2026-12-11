-- DESTRUCTIVE TEST TEARDOWN ONLY.
BEGIN;
-- Configuration removal is not reversed: never recreate a retired connection
-- or resume its work automatically. Recovery requires the deployment backup.
COMMIT;
