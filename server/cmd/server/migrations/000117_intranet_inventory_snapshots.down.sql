-- DESTRUCTIVE TEST TEARDOWN ONLY.
-- Production recovery uses a verified backup or a forward fix.
DROP VIEW public.intranet_current_service,public.intranet_current_host,public.intranet_current_scan;
DROP TABLE public.intranet_service_snapshot,public.intranet_host_snapshot;
DROP INDEX public.intranet_scan_latest_inventory;
