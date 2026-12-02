ALTER TABLE integration_endpoint
    ADD COLUMN response_notes jsonb NOT NULL DEFAULT '{}'::jsonb;
