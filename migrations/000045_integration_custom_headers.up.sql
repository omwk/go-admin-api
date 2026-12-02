BEGIN;

ALTER TABLE integration
    ADD COLUMN headers jsonb NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE integration_endpoint
    ADD COLUMN headers jsonb NOT NULL DEFAULT '{}'::jsonb;

COMMIT;
