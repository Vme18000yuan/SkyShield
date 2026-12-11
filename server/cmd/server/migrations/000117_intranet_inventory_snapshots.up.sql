-- Keep canonical asset identities and immutable evidence. Inventory fields are
-- isolated per scan, and become visible together only after successful completion.
CREATE TABLE public.intranet_host_snapshot (
 project_id uuid NOT NULL,
 scan_id uuid NOT NULL,
 host_id uuid NOT NULL REFERENCES public.intranet_host(id),
 hostname text NOT NULL DEFAULT '',
 operating_system text NOT NULL DEFAULT '',
 first_seen_at timestamptz NOT NULL,
 last_seen_at timestamptz NOT NULL,
 PRIMARY KEY(scan_id,host_id),
 FOREIGN KEY(project_id,scan_id) REFERENCES public.intranet_scan(project_id,id) ON DELETE CASCADE
);
CREATE INDEX intranet_host_snapshot_project ON public.intranet_host_snapshot(project_id,scan_id);

CREATE TABLE public.intranet_service_snapshot (
 project_id uuid NOT NULL,
 scan_id uuid NOT NULL,
 service_id uuid NOT NULL REFERENCES public.intranet_service(id),
 service_name text NOT NULL DEFAULT '',
 version text NOT NULL DEFAULT '',
 banner text NOT NULL DEFAULT '',
 observation_id uuid REFERENCES public.intranet_observation(id) ON DELETE SET NULL,
 first_seen_at timestamptz NOT NULL,
 last_seen_at timestamptz NOT NULL,
 PRIMARY KEY(scan_id,service_id),
 FOREIGN KEY(project_id,scan_id) REFERENCES public.intranet_scan(project_id,id) ON DELETE CASCADE
);
CREATE INDEX intranet_service_snapshot_project ON public.intranet_service_snapshot(project_id,scan_id);
CREATE INDEX intranet_scan_latest_inventory ON public.intranet_scan(project_id,created_at DESC,id DESC)
 WHERE status='succeeded' AND mode IN ('discovery','assessment');

-- Request order, rather than completion order, prevents a slow older scan from
-- replacing a newer result. A successful empty scan is also a complete snapshot.
CREATE VIEW public.intranet_current_scan AS
 SELECT DISTINCT ON (project_id) project_id,id,created_at,finished_at
 FROM public.intranet_scan WHERE status='succeeded' AND mode IN ('discovery','assessment')
 ORDER BY project_id,created_at DESC,id DESC;

CREATE VIEW public.intranet_current_host AS
 SELECT h.id,h.project_id,h.ip,h.asset_id,s.scan_id,s.hostname,s.operating_system,s.first_seen_at,s.last_seen_at
 FROM public.intranet_host_snapshot s
 JOIN public.intranet_current_scan c ON c.project_id=s.project_id AND c.id=s.scan_id
 JOIN public.intranet_host h ON h.id=s.host_id AND h.project_id=s.project_id;

CREATE VIEW public.intranet_current_service AS
 SELECT h.id,h.project_id,h.ip,h.port,h.protocol,h.asset_id,s.scan_id,s.service_name,s.version,s.banner,s.observation_id,s.first_seen_at,s.last_seen_at
 FROM public.intranet_service_snapshot s
 JOIN public.intranet_current_scan c ON c.project_id=s.project_id AND c.id=s.scan_id
 JOIN public.intranet_service h ON h.id=s.service_id AND h.project_id=s.project_id;

-- Upgrade existing projects immediately using only their latest successful
-- network scan. Never copy the accumulated host/service metadata into a snapshot.
-- This temporary helper mirrors repository.detailString for historical JSON.
CREATE FUNCTION pg_temp.intranet_snapshot_detail(d jsonb, VARIADIC keys text[])
 RETURNS text LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE k text; v text;
BEGIN
 FOREACH k IN ARRAY keys LOOP
   IF jsonb_typeof(d->k)='string' THEN
     v:=d->>k;
     IF v ~ '[^[:space:]]' THEN RETURN left(v,2000); END IF;
   END IF;
 END LOOP;
 RETURN '';
END $$;

DO $$
DECLARE o record; host_name text; os_name text; svc_name text; svc_version text; svc_banner text;
BEGIN
 FOR o IN
   SELECT v.*,h.id AS host_id,s.id AS service_id
   FROM public.intranet_current_scan c
   JOIN public.intranet_observation v ON v.project_id=c.project_id AND v.scan_id=c.id
   JOIN public.intranet_host h ON h.project_id=v.project_id AND h.ip=v.ip
   LEFT JOIN public.intranet_service s ON s.project_id=v.project_id AND s.ip=v.ip AND s.port=v.port AND s.protocol='tcp'
   ORDER BY v.scan_id,v.observed_at,v.id
 LOOP
   host_name:=pg_temp.intranet_snapshot_detail(o.details,'hostname','computer_name');
   os_name:=pg_temp.intranet_snapshot_detail(o.details,'os','os_version','operating_system');
   INSERT INTO public.intranet_host_snapshot(project_id,scan_id,host_id,hostname,operating_system,first_seen_at,last_seen_at)
   VALUES(o.project_id,o.scan_id,o.host_id,host_name,os_name,o.observed_at,o.observed_at)
   ON CONFLICT(scan_id,host_id) DO UPDATE SET
    hostname=COALESCE(NULLIF(EXCLUDED.hostname,''),intranet_host_snapshot.hostname),
    operating_system=COALESCE(NULLIF(EXCLUDED.operating_system,''),intranet_host_snapshot.operating_system),
    first_seen_at=LEAST(intranet_host_snapshot.first_seen_at,EXCLUDED.first_seen_at),
    last_seen_at=GREATEST(intranet_host_snapshot.last_seen_at,EXCLUDED.last_seen_at);
   IF o.service_id IS NULL THEN CONTINUE; END IF;
   svc_name:=pg_temp.intranet_snapshot_detail(o.details,'service','service_name','protocol');
   svc_version:=pg_temp.intranet_snapshot_detail(o.details,'version');
   svc_banner:=pg_temp.intranet_snapshot_detail(o.details,'banner','title');
   -- Same correction as repository.serviceIdentity; source JSON is untouched.
   IF btrim(svc_banner,E' \t\n\r') ~* E'^[^\r\n<>]{0,12}host ''[^''\r\n]+'' is not allowed to connect to this mysql server\\.?$' THEN
     svc_name:='mysql';
     svc_version:='';
   END IF;
   INSERT INTO public.intranet_service_snapshot(project_id,scan_id,service_id,service_name,version,banner,observation_id,first_seen_at,last_seen_at)
   VALUES(o.project_id,o.scan_id,o.service_id,svc_name,svc_version,svc_banner,o.id,o.observed_at,o.observed_at)
   ON CONFLICT(scan_id,service_id) DO UPDATE SET
    service_name=COALESCE(NULLIF(EXCLUDED.service_name,''),intranet_service_snapshot.service_name),
    version=CASE
      WHEN NULLIF(EXCLUDED.service_name,'') IS NOT NULL AND NULLIF(intranet_service_snapshot.service_name,'') IS NOT NULL
       AND lower(EXCLUDED.service_name)<>lower(intranet_service_snapshot.service_name) THEN EXCLUDED.version
      ELSE COALESCE(NULLIF(EXCLUDED.version,''),intranet_service_snapshot.version)
    END,
    banner=COALESCE(NULLIF(EXCLUDED.banner,''),intranet_service_snapshot.banner),
    observation_id=EXCLUDED.observation_id,
    first_seen_at=LEAST(intranet_service_snapshot.first_seen_at,EXCLUDED.first_seen_at),
    last_seen_at=GREATEST(intranet_service_snapshot.last_seen_at,EXCLUDED.last_seen_at);
 END LOOP;
END $$;
DROP FUNCTION pg_temp.intranet_snapshot_detail(jsonb,text[]);
