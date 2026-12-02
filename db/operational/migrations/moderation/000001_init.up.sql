-- Schema moderation: reports, append-only moderation audit and outbox.
-- Reporter identity is stored for duplicate prevention but is never returned
-- to moderators or included in events.

CREATE TABLE moderation.reports (
    id              uuid PRIMARY KEY,
    reporter_id     uuid NOT NULL,
    reporter_ref    text NOT NULL CHECK (reporter_ref ~ '^act_[a-z2-7]{26}$'),
    target_type     text NOT NULL CHECK (target_type IN ('DISCUSSION', 'COMMENT')),
    target_id       uuid NOT NULL,
    target_excerpt  text NOT NULL CHECK (char_length(target_excerpt) BETWEEN 1 AND 200),
    reason_code     text NOT NULL
                      CHECK (reason_code IN ('SPAM', 'HARASSMENT', 'HATE',
                                             'MISINFORMATION', 'ADULT', 'OTHER')),
    detail          text CHECK (detail IS NULL OR char_length(detail) <= 500),
    status          text NOT NULL DEFAULT 'PENDING'
                      CHECK (status IN ('PENDING', 'RESOLVED', 'DISMISSED')),
    resolved_by     uuid,
    resolved_at     timestamptz,
    resolution_note text CHECK (resolution_note IS NULL OR char_length(resolution_note) <= 1000),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CHECK ((status = 'PENDING' AND resolved_at IS NULL)
        OR (status <> 'PENDING' AND resolved_at IS NOT NULL))
);

CREATE INDEX reports_status_created_idx
    ON moderation.reports (status, created_at DESC, id DESC);
CREATE INDEX reports_created_idx ON moderation.reports (created_at DESC, id DESC);
CREATE INDEX reports_target_idx ON moderation.reports (target_type, target_id, created_at DESC);
CREATE UNIQUE INDEX reports_one_pending_per_reporter_target_idx
    ON moderation.reports (reporter_id, target_type, target_id)
    WHERE status = 'PENDING';

CREATE TABLE moderation.moderation_actions (
    id                     uuid PRIMARY KEY,
    action_type            text NOT NULL
                             CHECK (action_type IN ('HIDE', 'UNHIDE', 'RESOLVE_REPORT', 'DISMISS_REPORT')),
    target_type            text NOT NULL CHECK (target_type IN ('DISCUSSION', 'COMMENT')),
    target_id              uuid NOT NULL,
    report_id              uuid REFERENCES moderation.reports(id) ON DELETE SET NULL,
    moderator_id           uuid NOT NULL,
    moderator_ref          text NOT NULL CHECK (moderator_ref ~ '^act_[a-z2-7]{26}$'),
    moderator_pseudonym_id uuid NOT NULL,
    moderator_handle       text NOT NULL CHECK (moderator_handle ~ '^[A-Za-z0-9_]{3,30}$'),
    reason_code            text CHECK (reason_code IS NULL OR reason_code IN
                             ('SPAM', 'HARASSMENT', 'HATE', 'MISINFORMATION', 'ADULT', 'OTHER')),
    note                   text CHECK (note IS NULL OR char_length(note) <= 1000),
    created_at             timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX moderation_actions_target_idx
    ON moderation.moderation_actions (target_type, target_id, created_at DESC);
CREATE INDEX moderation_actions_report_idx ON moderation.moderation_actions (report_id);
CREATE INDEX moderation_actions_created_idx
    ON moderation.moderation_actions (created_at DESC, id DESC);

CREATE TABLE moderation.outbox_events (
    id               bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    event_id         uuid NOT NULL UNIQUE,
    event_type       text NOT NULL,
    schema_version   integer NOT NULL DEFAULT 1 CHECK (schema_version >= 1),
    producer         text NOT NULL,
    aggregate_type   text NOT NULL,
    aggregate_id     text NOT NULL,
    actor_ref        text,
    trace_id         char(32),
    occurred_at      timestamptz NOT NULL,
    payload          jsonb NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    published_at     timestamptz,
    publish_attempts integer NOT NULL DEFAULT 0 CHECK (publish_attempts >= 0),
    last_error       text
);

CREATE INDEX outbox_unpublished_idx ON moderation.outbox_events (id) WHERE published_at IS NULL;

REVOKE ALL ON ALL TABLES IN SCHEMA moderation FROM PUBLIC;
REVOKE ALL ON ALL SEQUENCES IN SCHEMA moderation FROM PUBLIC;

GRANT SELECT, INSERT, UPDATE ON moderation.reports TO moderation_svc;
GRANT SELECT, INSERT ON moderation.moderation_actions TO moderation_svc;
GRANT SELECT, INSERT ON moderation.outbox_events TO moderation_svc;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA moderation TO moderation_svc;

GRANT SELECT ON moderation.outbox_events TO outbox_pub;
GRANT UPDATE (published_at, publish_attempts, last_error) ON moderation.outbox_events TO outbox_pub;
