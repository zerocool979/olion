-- Schema discussion: categories, discussions, comments, votes and outbox.
-- author_id/pseudonym_id are logical references to the auth schema; there is
-- deliberately no cross-schema foreign key.

CREATE TABLE discussion.categories (
    id           uuid PRIMARY KEY,
    name         text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    slug         text NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9]+(-[a-z0-9]+)*$'),
    description  text CHECK (description IS NULL OR char_length(description) <= 500),
    color        text CHECK (color IS NULL OR char_length(color) <= 32),
    border_color text CHECK (border_color IS NULL OR char_length(border_color) <= 32),
    parent_id    uuid REFERENCES discussion.categories(id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    CHECK (parent_id IS NULL OR parent_id <> id)
);

CREATE INDEX categories_parent_idx ON discussion.categories (parent_id);
CREATE INDEX categories_name_idx ON discussion.categories (name);

CREATE TABLE discussion.discussions (
    id                  uuid PRIMARY KEY,
    category_id         uuid NOT NULL REFERENCES discussion.categories(id) ON DELETE RESTRICT,
    author_id           uuid NOT NULL,
    author_ref          text NOT NULL CHECK (author_ref ~ '^act_[a-z2-7]{26}$'),
    pseudonym_id        uuid NOT NULL,
    author_handle       text NOT NULL CHECK (author_handle ~ '^[A-Za-z0-9_]{3,30}$'),
    title               text NOT NULL CHECK (char_length(title) BETWEEN 5 AND 200),
    content             text NOT NULL CHECK (char_length(content) BETWEEN 10 AND 20000),
    mode                text NOT NULL
                          CHECK (mode IN ('INFORMATIF', 'KLARIFIKATIF', 'EKSPLORATIF',
                                          'EVALUATIF', 'ARGUMENTATIF', 'PRAKTIS',
                                          'ANONYMOUS', 'IDENTIFIED')),
    discipline          text NOT NULL
                          CHECK (discipline IN ('BEBAS', 'RASIONAL', 'AKADEMIK', 'PROFESIONAL')),
    view_count          integer NOT NULL DEFAULT 0 CHECK (view_count >= 0),
    score               integer NOT NULL DEFAULT 0,
    comment_count       integer NOT NULL DEFAULT 0 CHECK (comment_count >= 0),
    is_hidden           boolean NOT NULL DEFAULT false,
    hidden_at           timestamptz,
    hidden_by_action_id uuid,
    deleted_at          timestamptz,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX discussions_category_created_idx
    ON discussion.discussions (category_id, created_at DESC, id DESC);
CREATE INDEX discussions_created_idx
    ON discussion.discussions (created_at DESC, id DESC);
CREATE INDEX discussions_top_idx
    ON discussion.discussions (score DESC, created_at DESC, id DESC);
CREATE INDEX discussions_pseudonym_idx
    ON discussion.discussions (pseudonym_id, created_at DESC, id DESC);
CREATE INDEX discussions_author_idx ON discussion.discussions (author_id);
CREATE INDEX discussions_hidden_idx ON discussion.discussions (is_hidden) WHERE is_hidden;
CREATE INDEX discussions_search_idx
    ON discussion.discussions USING gin ((title || ' ' || content) gin_trgm_ops);

CREATE TABLE discussion.comments (
    id                  uuid PRIMARY KEY,
    discussion_id       uuid NOT NULL REFERENCES discussion.discussions(id) ON DELETE CASCADE,
    parent_id           uuid REFERENCES discussion.comments(id) ON DELETE CASCADE,
    depth               smallint NOT NULL CHECK (depth IN (1, 2)),
    author_id           uuid NOT NULL,
    author_ref          text NOT NULL CHECK (author_ref ~ '^act_[a-z2-7]{26}$'),
    pseudonym_id        uuid NOT NULL,
    author_handle       text NOT NULL CHECK (author_handle ~ '^[A-Za-z0-9_]{3,30}$'),
    content             text NOT NULL CHECK (char_length(content) BETWEEN 1 AND 5000),
    score               integer NOT NULL DEFAULT 0,
    is_hidden           boolean NOT NULL DEFAULT false,
    hidden_at           timestamptz,
    hidden_by_action_id uuid,
    deleted_at          timestamptz,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    CHECK ((depth = 1 AND parent_id IS NULL) OR (depth = 2 AND parent_id IS NOT NULL)),
    CHECK (parent_id IS NULL OR parent_id <> id)
);

CREATE INDEX comments_discussion_created_idx
    ON discussion.comments (discussion_id, created_at DESC, id DESC);
CREATE INDEX comments_parent_created_idx
    ON discussion.comments (parent_id, created_at DESC, id DESC);
CREATE INDEX comments_pseudonym_idx
    ON discussion.comments (pseudonym_id, created_at DESC, id DESC);
CREATE INDEX comments_author_idx ON discussion.comments (author_id);
CREATE INDEX comments_hidden_idx ON discussion.comments (is_hidden) WHERE is_hidden;

CREATE TABLE discussion.votes (
    id            uuid PRIMARY KEY,
    user_id       uuid NOT NULL,
    target_type   text NOT NULL CHECK (target_type IN ('DISCUSSION', 'COMMENT')),
    discussion_id uuid REFERENCES discussion.discussions(id) ON DELETE CASCADE,
    comment_id    uuid REFERENCES discussion.comments(id) ON DELETE CASCADE,
    value         smallint NOT NULL CHECK (value IN (-1, 1)),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    CHECK (
        (target_type = 'DISCUSSION' AND discussion_id IS NOT NULL AND comment_id IS NULL)
        OR
        (target_type = 'COMMENT' AND comment_id IS NOT NULL AND discussion_id IS NULL)
    )
);

CREATE UNIQUE INDEX votes_user_discussion_idx
    ON discussion.votes (user_id, discussion_id) WHERE discussion_id IS NOT NULL;
CREATE UNIQUE INDEX votes_user_comment_idx
    ON discussion.votes (user_id, comment_id) WHERE comment_id IS NOT NULL;
CREATE INDEX votes_discussion_idx ON discussion.votes (discussion_id) WHERE discussion_id IS NOT NULL;
CREATE INDEX votes_comment_idx ON discussion.votes (comment_id) WHERE comment_id IS NOT NULL;

CREATE TABLE discussion.outbox_events (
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

CREATE INDEX outbox_unpublished_idx ON discussion.outbox_events (id) WHERE published_at IS NULL;

REVOKE ALL ON ALL TABLES IN SCHEMA discussion FROM PUBLIC;
REVOKE ALL ON ALL SEQUENCES IN SCHEMA discussion FROM PUBLIC;

GRANT SELECT, INSERT, UPDATE, DELETE
    ON discussion.categories, discussion.discussions, discussion.comments, discussion.votes
    TO discussion_svc;
GRANT SELECT, INSERT ON discussion.outbox_events TO discussion_svc;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA discussion TO discussion_svc;

GRANT SELECT ON discussion.outbox_events TO outbox_pub;
GRANT UPDATE (published_at, publish_attempts, last_error) ON discussion.outbox_events TO outbox_pub;
