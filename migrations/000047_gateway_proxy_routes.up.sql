BEGIN;
ALTER TABLE api_route
    ADD COLUMN route_type text NOT NULL DEFAULT 'native' CHECK (route_type IN ('native','proxy')),
    ADD COLUMN integration_id bigint REFERENCES integration(id),
    ADD COLUMN endpoint_id bigint REFERENCES integration_endpoint(id);

ALTER TABLE api_route
    DROP CONSTRAINT api_route_method_check,
    ADD CONSTRAINT api_route_method_check CHECK (method IN ('GET','HEAD','POST','PUT','PATCH','DELETE'));

ALTER TABLE integration_call_log
    DROP CONSTRAINT integration_call_log_caller_check,
    ADD CONSTRAINT integration_call_log_caller_check CHECK (caller IN ('debug','sync','gateway'));

ALTER TABLE api_route DROP CONSTRAINT api_route_tenant_id_method_path_key;
CREATE UNIQUE INDEX api_route_tenant_method_path
    ON api_route (tenant_id, method, path);
COMMIT;
