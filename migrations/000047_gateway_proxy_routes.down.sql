BEGIN;
DROP INDEX api_route_tenant_method_path;
ALTER TABLE api_route
    DROP COLUMN endpoint_id,
    DROP COLUMN integration_id,
    DROP COLUMN route_type,
    DROP CONSTRAINT api_route_method_check,
    ADD CONSTRAINT api_route_method_check CHECK (method IN ('GET','HEAD'));
ALTER TABLE api_route ADD CONSTRAINT api_route_tenant_id_method_path_key UNIQUE (tenant_id, method, path);
ALTER TABLE integration_call_log
    DROP CONSTRAINT integration_call_log_caller_check,
    ADD CONSTRAINT integration_call_log_caller_check CHECK (caller IN ('debug','sync'));
COMMIT;
