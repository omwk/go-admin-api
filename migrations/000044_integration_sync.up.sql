BEGIN;

ALTER TABLE integration_endpoint
    ADD COLUMN resource text CHECK (resource IN ('product','order','inventory','category')),
    ADD COLUMN items_path text,
    ADD COLUMN external_id_path text;

CREATE UNIQUE INDEX integration_endpoint_resource
    ON integration_endpoint (tenant_id, integration_id, resource)
    WHERE resource IS NOT NULL AND status = 'active';

ALTER TABLE platform DROP CONSTRAINT platform_auth_type_check;
ALTER TABLE platform ADD CONSTRAINT platform_auth_type_check
    CHECK (auth_type IN ('oauth2','oauth2_client','api_key','bearer','basic','cookie','session','none'));

INSERT INTO platform (code, name, auth_type, capabilities, config_schema, status)
SELECT 'integration:' || id, name, auth_type, '{"resources":[],"token_refresh":false}', '{}',
       CASE WHEN status = 'active' THEN 'active' ELSE 'disabled' END
FROM integration
ON CONFLICT (code) DO UPDATE SET
    name = EXCLUDED.name, auth_type = EXCLUDED.auth_type,
    capabilities = EXCLUDED.capabilities, status = EXCLUDED.status;

COMMIT;
