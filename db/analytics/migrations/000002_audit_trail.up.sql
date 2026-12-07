-- Person 2 / UTS Sistem Terdistribusi.
-- Tabel audit trail terpisah yang bersifat append-only.
--
-- Dijalankan setelah 000001_init.up.sql (schema `analytics` dibuat di sana).
-- Idempoten: aman dijalankan ulang oleh `docker compose up`.
BEGIN;

CREATE SCHEMA IF NOT EXISTS analytics;

-- Audit trail dipisahkan dari application_logs: application_logs merekam
-- observability teknis, audit_trail merekam jejak aksi bisnis yang bernilai
-- pembuktian (siapa, kapan, aksi apa, target apa, before/after, hasil).
CREATE TABLE IF NOT EXISTS analytics.audit_trail (
    audit_id             UUID PRIMARY KEY,
    occurred_at          TIMESTAMPTZ NOT NULL,
    actor_ref            TEXT NULL,
    source_service       TEXT NOT NULL,
    source_ip_or_origin  TEXT NOT NULL,
    action               TEXT NOT NULL,
    target_type          TEXT NOT NULL,
    target_id            TEXT NOT NULL,
    before_state         JSONB NULL,
    after_state          JSONB NULL,
    result               TEXT NOT NULL CHECK (result IN ('SUCCESS','FAILED','DENIED')),
    trace_id             TEXT NULL,
    request_id           TEXT NULL,
    recorded_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_audit_trail_occurred_at ON analytics.audit_trail (occurred_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_trail_actor_ref ON analytics.audit_trail (actor_ref);
CREATE INDEX IF NOT EXISTS idx_audit_trail_action ON analytics.audit_trail (action);
CREATE INDEX IF NOT EXISTS idx_audit_trail_target ON analytics.audit_trail (target_type, target_id);
CREATE INDEX IF NOT EXISTS idx_audit_trail_trace_id ON analytics.audit_trail (trace_id);

-- Append-only di level database. Trigger menolak UPDATE/DELETE/TRUNCATE
-- bahkan bila privilege diberikan secara tidak sengaja.
CREATE OR REPLACE FUNCTION analytics.reject_audit_trail_mutation()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    RAISE EXCEPTION 'analytics.audit_trail bersifat append-only: % tidak diizinkan', TG_OP
        USING ERRCODE = 'insufficient_privilege',
              HINT = 'Rekam koreksi sebagai baris audit baru, jangan mengubah baris lama.';
END;
$$;

DROP TRIGGER IF EXISTS trg_audit_trail_no_update_delete ON analytics.audit_trail;
CREATE TRIGGER trg_audit_trail_no_update_delete
    BEFORE UPDATE OR DELETE ON analytics.audit_trail
    FOR EACH ROW
    EXECUTE FUNCTION analytics.reject_audit_trail_mutation();

DROP TRIGGER IF EXISTS trg_audit_trail_no_truncate ON analytics.audit_trail;
CREATE TRIGGER trg_audit_trail_no_truncate
    BEFORE TRUNCATE ON analytics.audit_trail
    FOR EACH STATEMENT
    EXECUTE FUNCTION analytics.reject_audit_trail_mutation();

-- Role dibuat oleh roles.sql. Bila migrasi ini dijalankan lebih dulu, blok
-- berikut tidak melakukan apa pun; roles.sql menerapkan grant yang sama.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'analytics_writer') THEN
        EXECUTE 'REVOKE ALL ON analytics.audit_trail FROM analytics_writer';
        EXECUTE 'GRANT SELECT, INSERT ON analytics.audit_trail TO analytics_writer';
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'analytics_reader') THEN
        EXECUTE 'REVOKE ALL ON analytics.audit_trail FROM analytics_reader';
        EXECUTE 'GRANT SELECT ON analytics.audit_trail TO analytics_reader';
    END IF;
END
$$;

COMMIT;
