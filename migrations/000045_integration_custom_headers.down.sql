BEGIN;

ALTER TABLE integration_endpoint DROP COLUMN headers;
ALTER TABLE integration DROP COLUMN headers;

COMMIT;
