ALTER TABLE sys_permission DROP CONSTRAINT sys_permission_module_check;
ALTER TABLE sys_permission ADD CONSTRAINT sys_permission_module_check
    CHECK (module IN ('system', 'shop', 'product', 'trade', 'crm', 'share', 'sync', 'gateway', 'billing', 'integration'));

CREATE TABLE integration (
    id bigserial PRIMARY KEY,
    tenant_id bigint NOT NULL REFERENCES tenant(id),
    name text NOT NULL,
    base_url text NOT NULL,
    auth_type text NOT NULL CHECK (auth_type IN ('none', 'api_key', 'bearer', 'basic', 'oauth2_client')),
    auth_config_enc bytea,
    auth_nonce bytea,
    auth_key_version integer,
    timeout_ms integer NOT NULL DEFAULT 10000 CHECK (timeout_ms BETWEEN 1000 AND 60000),
    retry_max integer NOT NULL DEFAULT 0 CHECK (retry_max BETWEEN 0 AND 5),
    qps_limit integer NOT NULL DEFAULT 0 CHECK (qps_limit >= 0),
    status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled', 'deleted')),
    extra jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_by bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, name)
);
