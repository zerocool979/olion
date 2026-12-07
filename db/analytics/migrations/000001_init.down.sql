-- Revert tabel analytics. Jalankan setelah 000002_audit_trail.down.sql.
BEGIN;

SET LOCAL search_path = analytics, public;

DROP TABLE IF EXISTS pipeline_errors;
DROP TABLE IF EXISTS application_logs;
DROP TABLE IF EXISTS moderation_metrics;
DROP TABLE IF EXISTS daily_activity_metrics;
DROP TABLE IF EXISTS processed_events;
DROP TABLE IF EXISTS raw_events;

-- Schema hanya dihapus bila sudah kosong (audit trail direvert lebih dulu).
DROP SCHEMA IF EXISTS analytics;

COMMIT;
