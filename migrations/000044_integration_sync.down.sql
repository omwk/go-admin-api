BEGIN;

UPDATE platform SET auth_type = 'api_key'
WHERE auth_type NOT IN ('oauth2','api_key','cookie','session');

ALTER TABLE platform DROP CONSTRAINT platform_auth_type_check;
ALTER TABLE platform ADD CONSTRAINT platform_auth_type_check
    CHECK (auth_type IN ('oauth2','api_key','cookie','session'));

DROP INDEX integration_endpoint_resource;
ALTER TABLE integration_endpoint DROP COLUMN resource, DROP COLUMN items_path, DROP COLUMN external_id_path;

COMMIT;
