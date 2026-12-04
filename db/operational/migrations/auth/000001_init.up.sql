-- Schema auth: accounts, public pseudonyms, one-time/refresh tokens and the
-- transactional outbox. No foreign keys or grants cross schema boundaries.

CREATE TABLE auth.users (
    id                uuid PRIMARY KEY,
    email             citext NOT NULL UNIQUE,
    password_hash     text NOT NULL,
    google_sub        text UNIQUE,
    role              text NOT NULL DEFAULT 'USER'
                        CHECK (role IN ('USER', 'EXPERT', 'MODERATOR', 'ADMIN')),
    status            text NOT NULL DEFAULT 'ACTIVE'
                        CHECK (status IN ('ACTIVE', 'SUSPENDED')),
    token_version     integer NOT NULL DEFAULT 0 CHECK (token_version >= 0),
    actor_ref         text NOT NULL UNIQUE
                        CHECK (actor_ref ~ '^act_[a-z2-7]{26}$'),
    email_verified_at timestamptz,
    last_login_at     timestamptz,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX users_role_idx ON auth.users (role);
CREATE INDEX users_status_idx ON auth.users (status);
CREATE INDEX users_created_at_idx ON auth.users (created_at DESC, id DESC);

CREATE TABLE auth.pseudonyms (
    id          uuid PRIMARY KEY,
    user_id     uuid NOT NULL REFERENCES auth.users(id) ON DELETE CASCADE,
    handle      citext NOT NULL UNIQUE
                  CHECK (handle ~ '^[A-Za-z0-9_]{3,30}$'),
    bio         text CHECK (bio IS NULL OR char_length(bio) <= 300),
    avatar_url  text CHECK (avatar_url IS NULL OR char_length(avatar_url) <= 2048),
    is_active   boolean NOT NULL DEFAULT true,
    created_at  timestamptz NOT NULL DEFAULT now(),
    retired_at  timestamptz,
    CHECK ((is_active AND retired_at IS NULL) OR (NOT is_active AND retired_at IS NOT NULL))
);

-- Exactly one active pseudonym per user.
CREATE UNIQUE INDEX pseudonyms_one_active_per_user_idx
    ON auth.pseudonyms (user_id) WHERE is_active;
CREATE INDEX pseudonyms_user_id_idx ON auth.pseudonyms (user_id, created_at DESC);
CREATE INDEX pseudonyms_handle_idx ON auth.pseudonyms (handle);

CREATE TABLE auth.auth_tokens (
    id           uuid PRIMARY KEY,
    user_id      uuid NOT NULL REFERENCES auth.users(id) ON DELETE CASCADE,
    token_hash   text NOT NULL UNIQUE,
    purpose      text NOT NULL
                   CHECK (purpose IN ('EMAIL_VERIFY', 'PASSWORD_RESET', 'REFRESH')),
    family_id    uuid,
    expires_at   timestamptz NOT NULL,
    consumed_at  timestamptz,
    created_at   timestamptz NOT NULL DEFAULT now(),
    CHECK (purpose <> 'REFRESH' OR family_id IS NOT NULL)
);

CREATE INDEX auth_tokens_user_purpose_idx ON auth.auth_tokens (user_id, purpose, consumed_at);
CREATE INDEX auth_tokens_expires_idx ON auth.auth_tokens (expires_at);
CREATE INDEX auth_tokens_family_idx ON auth.auth_tokens (family_id) WHERE family_id IS NOT NULL;

CREATE TABLE auth.outbox_events (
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

CREATE INDEX outbox_unpublished_idx ON auth.outbox_events (id) WHERE published_at IS NULL;

REVOKE ALL ON ALL TABLES IN SCHEMA auth FROM PUBLIC;
REVOKE ALL ON ALL SEQUENCES IN SCHEMA auth FROM PUBLIC;

GRANT SELECT, INSERT, UPDATE, DELETE ON auth.users, auth.pseudonyms, auth.auth_tokens TO auth_svc;
GRANT SELECT, INSERT ON auth.outbox_events TO auth_svc;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA auth TO auth_svc;

GRANT SELECT ON auth.outbox_events TO outbox_pub;
GRANT UPDATE (published_at, publish_attempts, last_error) ON auth.outbox_events TO outbox_pub;
