CREATE TABLE public.user_tool_workspace (
    tenant_id uuid NOT NULL REFERENCES public.tenant(id) ON DELETE CASCADE,
    owner_user_id integer NOT NULL REFERENCES public.auth_user(id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('repeater', 'notebook')),
    revision bigint NOT NULL CHECK (revision > 0),
    mutation_id uuid NOT NULL,
    document text NOT NULL CHECK (octet_length(document) <= 33554432),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (tenant_id, owner_user_id, kind)
);
