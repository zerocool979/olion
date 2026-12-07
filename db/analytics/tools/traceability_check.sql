-- Verifikasi satu transaksi dari Gateway sampai Analytics DB.
--
-- Pemakaian (di dalam container analytics-postgres):
--   psql -U olion_analytics_admin -d olion_analytics \
--        -v trace_id=367d0a1ed4e9e7b42f5748fab88b802d \
--        -f /db/analytics/tools/traceability_check.sql
--
-- Semua query hanya membaca (SELECT). Tidak ada UPDATE/DELETE.

\set ON_ERROR_STOP on
\if :{?trace_id}
\else
    \echo 'trace_id belum diisi: gunakan -v trace_id=<32 hex>'
    \quit 2
\endif

\echo '== 1. event mentah dari Kafka (analytics.raw_events) =='
SELECT event_id, event_type, producer, aggregate_type, aggregate_id,
       actor_ref, occurred_at, received_at
FROM analytics.raw_events
WHERE trace_id = :'trace_id'
ORDER BY occurred_at;

\echo '== 2. event yang lolos transformasi (analytics.processed_events) =='
SELECT event_id, event_type, event_date, actor_ref, processed_at, valid
FROM analytics.processed_events
WHERE trace_id = :'trace_id'
ORDER BY processed_at;

\echo '== 3. log terstruktur Gateway/Go service yang masuk lewat olion.system.logs.v1 =='
SELECT logged_at, service, level, request_id, left(message, 80) AS message
FROM analytics.application_logs
WHERE trace_id = :'trace_id'
ORDER BY logged_at;

\echo '== 4. audit trail aksi bisnis (append-only) =='
SELECT occurred_at, actor_ref, source_service, action, target_type, target_id,
       result, request_id, audit_id
FROM analytics.audit_trail
WHERE trace_id = :'trace_id'
ORDER BY occurred_at;

\echo '== 5. ringkasan per stage =='
SELECT
    (SELECT count(*) FROM analytics.raw_events        WHERE trace_id = :'trace_id') AS raw_events,
    (SELECT count(*) FROM analytics.processed_events  WHERE trace_id = :'trace_id') AS processed_events,
    (SELECT count(*) FROM analytics.application_logs  WHERE trace_id = :'trace_id') AS application_logs,
    (SELECT count(*) FROM analytics.audit_trail       WHERE trace_id = :'trace_id') AS audit_trail;
