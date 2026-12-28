-- +goose Up
-- People who sign in to the web UI. A user reaches an application through a
-- membership; tasks, monitors and webhooks still belong to the application.
CREATE TABLE users (
    id            text PRIMARY KEY,
    provider      text NOT NULL CHECK (provider IN ('google', 'github')),
    subject       text NOT NULL CHECK (subject <> ''), -- the provider's stable identifier, never the email
    email         text NOT NULL DEFAULT '',            -- for display only
    name          text NOT NULL DEFAULT '',
    status        text NOT NULL CHECK (status IN ('pending', 'active', 'rejected', 'disabled')),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    last_login_at timestamptz,
    UNIQUE (provider, subject)
);
CREATE INDEX users_pending_idx ON users (created_at) WHERE status = 'pending';

-- The default application may run shell tasks, reach private addresses and
-- ignore limits, so it never has members.
CREATE TABLE memberships (
    application_id text NOT NULL REFERENCES applications (id) ON DELETE CASCADE,
    user_id        text NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role           text NOT NULL CHECK (role IN ('owner', 'editor', 'viewer')),
    created_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (application_id, user_id),
    CHECK (application_id <> 'app_clockwork')
);
CREATE INDEX memberships_user_idx ON memberships (user_id);

CREATE TABLE sessions (
    token_hash   bytea PRIMARY KEY, -- SHA-256 of the session cookie
    user_id      text NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at   timestamptz NOT NULL,
    last_seen_at timestamptz NOT NULL,
    expires_at   timestamptz NOT NULL
);
CREATE INDEX sessions_user_idx ON sessions (user_id);
CREATE INDEX sessions_expires_idx ON sessions (expires_at);

-- An invitation to an application carries a role; one to Clockwork itself has
-- neither, and gives the new user a personal application.
CREATE TABLE invitations (
    id             text PRIMARY KEY,
    token_hash     bytea NOT NULL UNIQUE,
    application_id text REFERENCES applications (id) ON DELETE CASCADE,
    role           text CHECK (role IN ('owner', 'editor', 'viewer')),
    -- null: the operator. Cascades, so a deleted owner's links cannot turn into the operator's.
    invited_by     text REFERENCES users (id) ON DELETE CASCADE,
    created_at     timestamptz NOT NULL,
    expires_at     timestamptz NOT NULL,
    used_at        timestamptz,
    used_by        text REFERENCES users (id) ON DELETE SET NULL,
    CHECK (application_id <> 'app_clockwork'),
    CHECK ((application_id IS NULL) = (role IS NULL))
);
CREATE INDEX invitations_app_idx ON invitations (application_id, id DESC);
CREATE INDEX invitations_expires_idx ON invitations (expires_at);

-- +goose Down
DROP TABLE invitations;
DROP TABLE sessions;
DROP TABLE memberships;
DROP TABLE users;
