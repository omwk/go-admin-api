CREATE TABLE integration_endpoint (
    id bigserial PRIMARY KEY,
    tenant_id bigint NOT NULL REFERENCES tenant(id),
    integration_id bigint NOT NULL REFERENCES integration(id) ON DELETE RESTRICT,
    code text NOT NULL,
    name text NOT NULL,
    method text NOT NULL CHECK (method IN ('GET','POST','PUT','PATCH','DELETE')),
    path text NOT NULL CHECK (path LIKE '/%'),
    parameters jsonb NOT NULL DEFAULT '[]'::jsonb,
    body_template jsonb,
    response_sample jsonb,
    pagination_mode text NOT NULL DEFAULT 'none' CHECK (pagination_mode IN ('none','cursor','offset')),
    cursor_path text,
    offset_param text,
    status text NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled','deleted')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, integration_id, code)
);

CREATE TABLE integration_call_log (
    id bigserial PRIMARY KEY,
    tenant_id bigint NOT NULL REFERENCES tenant(id),
    integration_id bigint NOT NULL,
    endpoint_id bigint NOT NULL,
    caller text NOT NULL CHECK (caller IN ('debug','sync')),
    status_code int NOT NULL,
    latency_ms int NOT NULL,
    req_bytes int NOT NULL DEFAULT 0,
    resp_bytes int NOT NULL DEFAULT 0,
    error_code text,
    trace_id text,
    called_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX integration_call_log_scope ON integration_call_log (tenant_id, integration_id, called_at DESC);
