-- Rollback tabel audit trail. Tabel analytics lain direvert oleh
-- 000001_init.down.sql yang dijalankan setelah file ini.
BEGIN;

DROP TRIGGER IF EXISTS trg_audit_trail_no_truncate ON analytics.audit_trail;
DROP TRIGGER IF EXISTS trg_audit_trail_no_update_delete ON analytics.audit_trail;
DROP TABLE IF EXISTS analytics.audit_trail;
DROP FUNCTION IF EXISTS analytics.reject_audit_trail_mutation();

COMMIT;
