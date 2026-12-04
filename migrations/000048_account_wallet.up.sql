-- BE-IDN-054: consolidate per-key wallets into owner accounts.
BEGIN;
CREATE TABLE billing_account (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint NOT NULL REFERENCES tenant(id),
    owner_user_id bigint NOT NULL,
    name text NOT NULL,
    currency text NOT NULL DEFAULT 'CNY',
    status text NOT NULL DEFAULT 'active' CHECK (status IN ('active','frozen')),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id,owner_user_id)
);

ALTER TABLE wallet ADD COLUMN account_id bigint REFERENCES billing_account(id);
ALTER TABLE wallet ALTER COLUMN app_id DROP NOT NULL;
ALTER TABLE wallet DROP CONSTRAINT wallet_status_check;
ALTER TABLE wallet ADD CONSTRAINT wallet_status_check CHECK (status IN ('active','frozen','closed'));

ALTER TABLE api_client
    ADD COLUMN account_id bigint REFERENCES billing_account(id),
    ADD COLUMN spend_limit_daily_cents bigint NOT NULL DEFAULT 0 CHECK (spend_limit_daily_cents >= 0),
    ADD COLUMN spend_limit_monthly_cents bigint NOT NULL DEFAULT 0 CHECK (spend_limit_monthly_cents >= 0);

CREATE TABLE client_spend (
    client_id bigint NOT NULL,
    tenant_id bigint NOT NULL,
    day date NOT NULL,
    spent_cents bigint NOT NULL DEFAULT 0 CHECK (spent_cents >= 0),
    PRIMARY KEY (client_id,day),
    FOREIGN KEY (tenant_id,client_id) REFERENCES api_client(tenant_id,id) ON DELETE RESTRICT
);
CREATE INDEX idx_client_spend_tenant_day ON client_spend(tenant_id,day,client_id);

INSERT INTO billing_account (tenant_id,owner_user_id,name)
SELECT DISTINCT c.tenant_id,c.owner_user_id,u.username
FROM api_client c
JOIN sys_user u ON u.tenant_id=c.tenant_id AND u.id=c.owner_user_id;

INSERT INTO wallet (tenant_id,account_id,app_id,currency,balance_cents,frozen_cents,version,status,updated_at)
SELECT c.tenant_id,a.id,NULL,'CNY',coalesce(sum(w.balance_cents),0),coalesce(sum(w.frozen_cents),0),1,'active',now()
FROM api_client c
JOIN billing_account a ON a.tenant_id=c.tenant_id AND a.owner_user_id=c.owner_user_id
LEFT JOIN wallet w ON w.tenant_id=c.tenant_id AND w.app_id=c.app_id AND w.currency='CNY'
GROUP BY c.tenant_id,a.id
ON CONFLICT DO NOTHING;

UPDATE api_client c SET account_id=a.id
FROM billing_account a
WHERE a.tenant_id=c.tenant_id AND a.owner_user_id=c.owner_user_id;

UPDATE call_charge h SET wallet_id=w.id
FROM api_client c JOIN wallet w ON w.tenant_id=c.tenant_id AND w.account_id=c.account_id
WHERE h.tenant_id=c.tenant_id AND h.app_id=c.app_id AND h.state='reserved' AND h.source='wallet';

UPDATE wallet w SET status='closed',updated_at=now()
WHERE w.account_id IS NULL;

CREATE UNIQUE INDEX uq_wallet_account ON wallet(account_id) WHERE account_id IS NOT NULL;
CREATE INDEX idx_api_client_account ON api_client(tenant_id,account_id,id);

ALTER TABLE billing_statement ADD COLUMN account_id bigint REFERENCES billing_account(id);
ALTER TABLE billing_statement ALTER COLUMN app_id DROP NOT NULL;
CREATE UNIQUE INDEX uq_billing_statement_account ON billing_statement(tenant_id,account_id,currency,period_start) WHERE account_id IS NOT NULL;
ALTER TABLE billing_statement_line ADD COLUMN app_id text NOT NULL DEFAULT '';
ALTER TABLE billing_reconcile_diff ADD COLUMN account_id bigint REFERENCES billing_account(id);
CREATE OR REPLACE FUNCTION billing_retention_candidates(as_of timestamptz)
RETURNS TABLE(record_type text,record_id bigint,tenant_id bigint,app_id text,retained_until timestamptz)
LANGUAGE sql STABLE AS $$
 WITH records(kind,id,tenant_id,app_id,occurred_at,unresolved,account_id) AS (
  SELECT 'statement'::text,id,tenant_id,app_id,greatest(created_at,issued_at),status='draft',account_id FROM billing_statement
  UNION ALL SELECT 'adjustment',a.id,a.tenant_id,a.app_id,greatest(a.created_at,a.applied_at),a.status='open',c.account_id FROM billing_adjustment a LEFT JOIN api_client c ON c.tenant_id=a.tenant_id AND c.app_id=a.app_id
  UNION ALL SELECT 'wallet_txn',x.id,x.tenant_id,coalesce(h.app_id,w.app_id),x.occurred_at,false,w.account_id FROM wallet_txn x JOIN wallet w ON w.id=x.wallet_id AND w.tenant_id=x.tenant_id LEFT JOIN call_charge h ON h.tenant_id=x.tenant_id AND h.call_id=x.call_id
  UNION ALL SELECT 'unit_txn',id,tenant_id,app_id,occurred_at,false,NULL::bigint FROM unit_txn
  UNION ALL SELECT 'compensation',c.id,c.tenant_id,d.app_id,c.occurred_at,false,d.account_id FROM billing_compensation c JOIN billing_reconcile_diff d ON d.id=c.diff_id AND d.tenant_id=c.tenant_id
 ) SELECT r.kind,r.id,r.tenant_id,r.app_id,r.occurred_at+interval '3 years' FROM records r
 WHERE r.occurred_at+interval '3 years'<=as_of AND NOT r.unresolved
 AND NOT EXISTS(SELECT 1 FROM billing_adjustment a WHERE a.tenant_id=r.tenant_id AND (a.app_id IS NOT DISTINCT FROM r.app_id OR r.account_id IS NOT NULL AND a.app_id IN (SELECT app_id FROM api_client WHERE tenant_id=r.tenant_id AND account_id=r.account_id)) AND (a.status='open' OR greatest(a.created_at,a.applied_at)+interval '3 years'>as_of))
 AND NOT EXISTS(SELECT 1 FROM billing_reconcile_diff d WHERE d.tenant_id=r.tenant_id AND (d.app_id IS NOT DISTINCT FROM r.app_id OR r.account_id IS NOT NULL AND d.account_id=r.account_id) AND d.status='open')
 AND NOT EXISTS(SELECT 1 FROM call_charge c WHERE c.tenant_id=r.tenant_id AND (c.app_id IS NOT DISTINCT FROM r.app_id OR r.account_id IS NOT NULL AND c.app_id IN (SELECT app_id FROM api_client WHERE tenant_id=r.tenant_id AND account_id=r.account_id)) AND c.state='reserved');
$$;
CREATE OR REPLACE FUNCTION protect_billing_statement() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP='DELETE' OR OLD.status='issued' THEN RAISE EXCEPTION 'issued statement is immutable' USING ERRCODE='55000'; END IF;
 IF NEW.tenant_id<>OLD.tenant_id OR NEW.app_id IS DISTINCT FROM OLD.app_id OR NEW.account_id IS DISTINCT FROM OLD.account_id OR NEW.currency<>OLD.currency OR NEW.period_start<>OLD.period_start OR NEW.period_end<>OLD.period_end THEN
  RAISE EXCEPTION 'statement identity is immutable' USING ERRCODE='55000';
 END IF;
 IF NEW.status='issued' AND (NEW.total_cents::numeric<>(SELECT coalesce(sum(amount_cents::numeric),0) FROM billing_statement_line WHERE statement_id=OLD.id AND tenant_id=OLD.tenant_id)
  OR NEW.total_units::numeric<>(SELECT coalesce(sum(units::numeric),0) FROM billing_statement_line WHERE statement_id=OLD.id AND tenant_id=OLD.tenant_id)) THEN
  RAISE EXCEPTION 'statement totals do not match evidence' USING ERRCODE='55000';
 END IF;
 RETURN NEW;
END; $$;

CREATE OR REPLACE FUNCTION gateway_admit_call(payload jsonb, freeze_hash text) RETURNS jsonb
LANGUAGE plpgsql SECURITY INVOKER AS $$
DECLARE
    c api_call%ROWTYPE;
    h call_charge%ROWTYPE;
    quota_row api_quota%ROWTYPE;
    e entitlement%ROWTYPE;
    w wallet%ROWTYPE;
    client api_client%ROWTYPE;
    account billing_account%ROWTYPE;
    changed integer;
    daily_limit bigint;
    monthly_limit bigint;
    quota_limit bigint;
    quota_kind text;
    day_start date;
    month_start date;
    quota_keys text[];
    reset_times timestamptz[];
    denied jsonb;
    pre bigint;
    amount bigint;
    spent numeric;
    i integer;
    reserved_at timestamptz;
BEGIN
    c := jsonb_populate_record(NULL::api_call,payload);
    c.result := coalesce(c.result,'null'::jsonb);
    reserved_at := (payload->>'reserve_at')::timestamptz;
    INSERT INTO api_call SELECT c.* ON CONFLICT DO NOTHING;
    GET DIAGNOSTICS changed = ROW_COUNT;
    IF changed=0 THEN RETURN jsonb_build_object('inserted',false,'code',0); END IF;
    INSERT INTO api_call_log(call_id,tenant_id,client_id,route_id,route_version,trace_id,request_id,method,path,ip_hash,called_at,state,admitted,status_code,latency_ms,req_bytes,resp_bytes,billing_mode)
    VALUES(c.call_id,c.tenant_id,c.client_id,c.route_id,c.route_version,c.trace_id,c.request_id,c.method,c.path,c.ip_hash,c.called_at,'processing',c.admitted,0,0,0,0,c.billing_mode);
    IF NOT c.admitted THEN RETURN jsonb_build_object('inserted',true,'code',0); END IF;
    IF c.billing_mode='per_call' THEN
        IF c.currency<>'CNY' OR c.price_cents<=0 OR c.charge_units<=0
          OR c.price_cents::numeric*c.charge_units>9223372036854775807 THEN
            RETURN jsonb_build_object('inserted',true,'code',10001);
        END IF;
        pre := c.price_cents*c.charge_units;
        INSERT INTO call_charge(call_id,tenant_id,wallet_id,app_id,currency,route_id,route_version,price_cents,units,pre_cents,state,actual_cents,created_at,deadline_at,source)
        VALUES(c.call_id,c.tenant_id,0,c.app_id,c.currency,c.route_id,c.route_version,c.price_cents,c.charge_units,pre,'reserved',0,c.called_at,c.deadline_at,'pending') ON CONFLICT DO NOTHING;
        SELECT * INTO h FROM call_charge WHERE call_id=c.call_id AND tenant_id=c.tenant_id FOR UPDATE;
        IF NOT FOUND OR h.app_id<>c.app_id OR h.currency<>c.currency OR h.route_id<>c.route_id
          OR h.route_version<>c.route_version OR h.price_cents<>c.price_cents OR h.units<>c.charge_units
          OR h.created_at<>c.called_at OR h.deadline_at<>c.deadline_at THEN
            RETURN jsonb_build_object('inserted',true,'code',10006);
        END IF;
    END IF;
    SELECT quota_daily,quota_monthly INTO daily_limit,monthly_limit FROM api_client_route
    WHERE tenant_id=c.tenant_id AND client_id=c.client_id AND route_id=c.route_id
      AND status='active' AND (expires_at IS NULL OR expires_at>c.called_at) FOR SHARE;
    IF NOT FOUND THEN RETURN jsonb_build_object('inserted',true,'code',80104); END IF;
    day_start := (c.called_at AT TIME ZONE 'UTC')::date;
    month_start := date_trunc('month',c.called_at AT TIME ZONE 'UTC')::date;
    quota_keys := ARRAY['quota:'||c.client_id||':'||to_char(day_start,'YYYY-MM-DD'),'quota:'||c.client_id||':'||to_char(month_start,'YYYY-MM')];
    reset_times := ARRAY[(day_start+1)::timestamp AT TIME ZONE 'UTC',(month_start+interval '1 month')::timestamp AT TIME ZONE 'UTC'];
    FOR i IN 1..2 LOOP
        INSERT INTO api_quota(tenant_id,client_id,quota_key,admitted_count,reset_at)
        VALUES(c.tenant_id,c.client_id,quota_keys[i],0,reset_times[i]) ON CONFLICT DO NOTHING;
        SELECT * INTO STRICT quota_row FROM api_quota WHERE tenant_id=c.tenant_id AND client_id=c.client_id AND quota_key=quota_keys[i] FOR UPDATE;
        quota_limit := CASE WHEN i=1 THEN daily_limit ELSE monthly_limit END;
        quota_kind := CASE WHEN i=1 THEN 'daily_quota' ELSE 'monthly_quota' END;
        IF quota_limit>0 AND quota_row.admitted_count>=quota_limit THEN
            denied := jsonb_build_object('inserted',true,'code',10005,'kind',quota_kind,'reset_at',quota_row.reset_at,'limit',quota_limit);
        END IF;
    END LOOP;
    IF denied IS NOT NULL THEN RETURN denied; END IF;
    UPDATE api_quota SET admitted_count=admitted_count+1
    WHERE tenant_id=c.tenant_id AND client_id=c.client_id AND quota_key=ANY(quota_keys);
    IF c.billing_mode<>'per_call' OR h.state<>'reserved' THEN
        RETURN jsonb_build_object('inserted',true,'code',0);
    END IF;
    IF h.source<>'pending' THEN RETURN jsonb_build_object('inserted',true,'code',0); END IF;
    SELECT * INTO e FROM entitlement WHERE tenant_id=c.tenant_id AND app_id=c.app_id AND currency=c.currency
      AND status='active' AND starts_at<=reserved_at AND (ends_at IS NULL OR ends_at>reserved_at)
      AND route_id IN (0,c.route_id) AND remaining_units-reserved_units>=CASE WHEN quota_type='calls' THEN 1 ELSE c.charge_units END
    ORDER BY CASE kind WHEN 'free' THEN 0 ELSE 1 END,ends_at ASC NULLS LAST,id LIMIT 1 FOR UPDATE;
    IF FOUND THEN
        amount := CASE WHEN e.quota_type='calls' THEN 1 ELSE c.charge_units END;
        UPDATE entitlement SET reserved_units=reserved_units+amount,version=version+1
        WHERE id=e.id AND tenant_id=e.tenant_id AND version=e.version AND remaining_units-reserved_units>=amount RETURNING * INTO e;
        IF NOT FOUND THEN RETURN jsonb_build_object('inserted',true,'code',90104); END IF;
        INSERT INTO unit_txn(tenant_id,app_id,currency,entitlement_id,call_id,type,amount,remaining_delta,reserved_delta,remaining_after,reserved_after,version_after,idempotency_key,occurred_at,service_date)
        VALUES(e.tenant_id,e.app_id,e.currency,e.id,c.call_id,'reserve',amount,0,amount,e.remaining_units,e.reserved_units,e.version,'billing:unit:'||e.id||':'||e.version,reserved_at,day_start);
        UPDATE call_charge SET source=e.kind,entitlement_id=e.id,reserved_units=amount
        WHERE call_id=c.call_id AND tenant_id=c.tenant_id AND source='pending' AND state='reserved';
    ELSE
        SELECT * INTO client FROM api_client WHERE tenant_id=c.tenant_id AND id=c.client_id AND app_id=c.app_id AND status='active';
        IF NOT FOUND THEN RETURN jsonb_build_object('inserted',true,'code',80101); END IF;
        IF client.spend_limit_daily_cents>0 OR client.spend_limit_monthly_cents>0 THEN
            SELECT * INTO client FROM api_client WHERE tenant_id=c.tenant_id AND id=c.client_id AND app_id=c.app_id AND status='active' FOR UPDATE;
            IF NOT FOUND THEN RETURN jsonb_build_object('inserted',true,'code',80101); END IF;
        END IF;
        IF client.account_id IS NULL THEN
            INSERT INTO billing_account(tenant_id,owner_user_id,name)
            SELECT tenant_id,id,username FROM sys_user WHERE tenant_id=c.tenant_id AND id=client.owner_user_id AND status='active' AND deleted_at IS NULL
            ON CONFLICT(tenant_id,owner_user_id) DO NOTHING;
            SELECT id INTO client.account_id FROM billing_account WHERE tenant_id=c.tenant_id AND owner_user_id=client.owner_user_id;
            IF client.account_id IS NULL THEN RETURN jsonb_build_object('inserted',true,'code',90101); END IF;
            UPDATE api_client SET account_id=client.account_id WHERE tenant_id=c.tenant_id AND id=c.client_id;
        END IF;
        SELECT * INTO account FROM billing_account WHERE tenant_id=c.tenant_id AND id=client.account_id;
        IF NOT FOUND THEN RETURN jsonb_build_object('inserted',true,'code',90101); END IF;
        IF account.status<>'active' THEN RETURN jsonb_build_object('inserted',true,'code',90103); END IF;
        IF client.spend_limit_daily_cents>0 THEN
            SELECT coalesce(sum(spent_cents::numeric),0) INTO spent FROM client_spend WHERE client_id=client.id AND day=day_start;
            IF spent+pre>client.spend_limit_daily_cents THEN RETURN jsonb_build_object('inserted',true,'code',80204); END IF;
        END IF;
        IF client.spend_limit_monthly_cents>0 THEN
            SELECT coalesce(sum(spent_cents::numeric),0) INTO spent FROM client_spend WHERE client_id=client.id AND day>=month_start AND day<month_start+interval '1 month';
            IF spent+pre>client.spend_limit_monthly_cents THEN RETURN jsonb_build_object('inserted',true,'code',80204); END IF;
        END IF;
        INSERT INTO wallet(tenant_id,account_id,app_id,currency,balance_cents,frozen_cents,version,status,updated_at)
        VALUES(c.tenant_id,client.account_id,NULL,c.currency,0,0,1,'active',reserved_at) ON CONFLICT DO NOTHING;
        SELECT * INTO w FROM wallet WHERE tenant_id=c.tenant_id AND account_id=client.account_id AND currency=c.currency;
        IF NOT FOUND THEN RETURN jsonb_build_object('inserted',true,'code',90101); END IF;
        UPDATE call_charge SET source='wallet',wallet_id=w.id
        WHERE call_id=c.call_id AND tenant_id=c.tenant_id AND source='pending' AND state='reserved';
        UPDATE wallet SET frozen_cents=frozen_cents+pre,version=version+1,updated_at=reserved_at
        WHERE id=w.id AND tenant_id=c.tenant_id AND currency=c.currency AND status='active'
          AND balance_cents-frozen_cents>=pre RETURNING * INTO w;
        IF NOT FOUND THEN
            IF w.status<>'active' THEN RETURN jsonb_build_object('inserted',true,'code',90103); END IF;
            RETURN jsonb_build_object('inserted',true,'code',90102);
        END IF;
        INSERT INTO wallet_txn(tenant_id,wallet_id,type,amount_cents,balance_delta_cents,frozen_delta_cents,balance_after_cents,frozen_after_cents,version_after,call_id,idempotency_key,request_hash,actor_id,note,occurred_at,biz_type,biz_id,service_date)
        VALUES(c.tenant_id,w.id,'freeze',pre,0,pre,w.balance_cents,w.frozen_cents,w.version,c.call_id,'billing:call:'||c.tenant_id||':'||c.call_id||':freeze',freeze_hash,0,'',reserved_at,'api_call','',day_start);
    END IF;
    RETURN jsonb_build_object('inserted',true,'code',0);
END;
$$;
COMMIT;
