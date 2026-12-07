-- Analytics PostgreSQL schema (D-10). Only analytics-processor writes; analytics-api reads.
--
-- Person 2 / UTS Sistem Terdistribusi:
-- seluruh objek analytics berada di schema `analytics` agar nama tabel eksplisit
-- (analytics.raw_events, analytics.application_logs, analytics.audit_trail).
-- Migrasi ini idempoten: aman dijalankan ulang oleh `docker compose up`.
BEGIN;

CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE SCHEMA IF NOT EXISTS analytics;

-- Deployment lama menyimpan tabel di `public`. Pindahkan sekali tanpa
-- menimpa data bila schema `analytics` belum memiliki tabel tersebut.
DO $$
DECLARE
    relation TEXT;
BEGIN
    FOREACH relation IN ARRAY ARRAY[
        'raw_events',
        'processed_events',
        'daily_activity_metrics',
        'moderation_metrics',
        'application_logs',
        'pipeline_errors'
    ]
    LOOP
        IF to_regclass('public.' || relation) IS NOT NULL
           AND to_regclass('analytics.' || relation) IS NULL THEN
            EXECUTE format('ALTER TABLE public.%I SET SCHEMA analytics', relation);
        END IF;
    END LOOP;
END
$$;

SET LOCAL search_path = analytics, public;

CREATE TABLE IF NOT EXISTS raw_events (
    event_id        UUID PRIMARY KEY,
    event_type      TEXT NOT NULL,
    schema_version  INTEGER NOT NULL CHECK (schema_version >= 1),
    occurred_at     TIMESTAMPTZ NOT NULL,
    received_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    producer        TEXT NOT NULL,
    aggregate_type  TEXT NOT NULL,
    aggregate_id    TEXT NOT NULL,
    actor_ref       TEXT NULL,
    trace_id        TEXT NULL,
    payload         JSONB NOT NULL,
    raw_envelope    JSONB NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_raw_events_occurred_at ON raw_events (occurred_at);
CREATE INDEX IF NOT EXISTS idx_raw_events_event_type ON raw_events (event_type);
CREATE INDEX IF NOT EXISTS idx_raw_events_aggregate ON raw_events (aggregate_type, aggregate_id);

CREATE TABLE IF NOT EXISTS processed_events (
    event_id        UUID PRIMARY KEY REFERENCES raw_events(event_id) ON DELETE CASCADE,
    event_type      TEXT NOT NULL,
    schema_version  INTEGER NOT NULL CHECK (schema_version >= 1),
    event_date      DATE NOT NULL,
    occurred_at     TIMESTAMPTZ NOT NULL,
    processed_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    producer        TEXT NOT NULL,
    aggregate_type  TEXT NOT NULL,
    aggregate_id    TEXT NOT NULL,
    actor_ref       TEXT NULL,
    trace_id        TEXT NULL,
    payload         JSONB NOT NULL,
    valid           BOOLEAN NOT NULL DEFAULT TRUE
);

CREATE INDEX IF NOT EXISTS idx_processed_events_event_date ON processed_events (event_date);
CREATE INDEX IF NOT EXISTS idx_processed_events_type_date ON processed_events (event_type, event_date);

CREATE TABLE IF NOT EXISTS daily_activity_metrics (
    metric_date           DATE PRIMARY KEY,
    new_users             INTEGER NOT NULL DEFAULT 0 CHECK (new_users >= 0),
    login_successes       INTEGER NOT NULL DEFAULT 0 CHECK (login_successes >= 0),
    discussions_created   INTEGER NOT NULL DEFAULT 0 CHECK (discussions_created >= 0),
    discussions_updated   INTEGER NOT NULL DEFAULT 0 CHECK (discussions_updated >= 0),
    discussions_deleted   INTEGER NOT NULL DEFAULT 0 CHECK (discussions_deleted >= 0),
    comments_created      INTEGER NOT NULL DEFAULT 0 CHECK (comments_created >= 0),
    comments_updated      INTEGER NOT NULL DEFAULT 0 CHECK (comments_updated >= 0),
    comments_deleted      INTEGER NOT NULL DEFAULT 0 CHECK (comments_deleted >= 0),
    votes_cast            INTEGER NOT NULL DEFAULT 0 CHECK (votes_cast >= 0),
    reports_submitted     INTEGER NOT NULL DEFAULT 0 CHECK (reports_submitted >= 0),
    moderation_actions    INTEGER NOT NULL DEFAULT 0 CHECK (moderation_actions >= 0),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS moderation_metrics (
    metric_date             DATE PRIMARY KEY,
    reports_submitted       INTEGER NOT NULL DEFAULT 0 CHECK (reports_submitted >= 0),
    reports_resolved        INTEGER NOT NULL DEFAULT 0 CHECK (reports_resolved >= 0),
    reports_dismissed       INTEGER NOT NULL DEFAULT 0 CHECK (reports_dismissed >= 0),
    hide_actions            INTEGER NOT NULL DEFAULT 0 CHECK (hide_actions >= 0),
    unhide_actions          INTEGER NOT NULL DEFAULT 0 CHECK (unhide_actions >= 0),
    moderation_actions_total INTEGER NOT NULL DEFAULT 0 CHECK (moderation_actions_total >= 0),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS application_logs (
    log_id       UUID PRIMARY KEY,
    logged_at    TIMESTAMPTZ NOT NULL,
    received_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    level        TEXT NOT NULL CHECK (level IN ('DEBUG','INFO','WARN','ERROR')),
    service      TEXT NOT NULL,
    environment  TEXT NOT NULL DEFAULT 'development',
    trace_id     TEXT NULL,
    request_id   TEXT NULL,
    message      TEXT NOT NULL,
    fields       JSONB NOT NULL DEFAULT '{}'::jsonb,
    CONSTRAINT uq_application_logs_log_id UNIQUE (log_id)
);

CREATE INDEX IF NOT EXISTS idx_application_logs_logged_at ON application_logs (logged_at DESC);
CREATE INDEX IF NOT EXISTS idx_application_logs_level ON application_logs (level);
CREATE INDEX IF NOT EXISTS idx_application_logs_service ON application_logs (service);

CREATE TABLE IF NOT EXISTS pipeline_errors (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    occurred_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    stage           TEXT NOT NULL CHECK (stage IN ('PARSE','VALIDATE','TRANSFORM','LOAD','CONSUME')),
    event_id        UUID NULL,
    event_type      TEXT NULL,
    source_topic    TEXT NULL,
    source_partition INTEGER NULL,
    source_offset   BIGINT NULL,
    trace_id        TEXT NULL,
    error_code      TEXT NOT NULL,
    error_message   TEXT NOT NULL,
    payload_preview JSONB NULL
);

CREATE INDEX IF NOT EXISTS idx_pipeline_errors_occurred_at ON pipeline_errors (occurred_at DESC);
CREATE INDEX IF NOT EXISTS idx_pipeline_errors_stage ON pipeline_errors (stage);
CREATE INDEX IF NOT EXISTS idx_pipeline_errors_event_id ON pipeline_errors (event_id);

COMMIT;
