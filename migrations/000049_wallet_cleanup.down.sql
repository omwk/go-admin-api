-- irreversible: Removed legacy wallet rows and their ledger entries cannot be reconstructed.
BEGIN;
ALTER TABLE wallet DROP CONSTRAINT wallet_account_unique;
ALTER TABLE wallet ALTER COLUMN account_id DROP NOT NULL;
ALTER TABLE wallet ADD COLUMN app_id text;
ALTER TABLE wallet ADD CONSTRAINT wallet_app_id_currency_key UNIQUE (app_id,currency);
CREATE INDEX idx_wallet_tenant ON wallet(tenant_id,app_id);
CREATE UNIQUE INDEX uq_wallet_account ON wallet(account_id) WHERE account_id IS NOT NULL;
ALTER TABLE wallet DROP CONSTRAINT wallet_status_check;
ALTER TABLE wallet ADD CONSTRAINT wallet_status_check CHECK (status IN ('active','frozen','closed'));
COMMIT;
