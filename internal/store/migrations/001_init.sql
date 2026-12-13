CREATE TABLE IF NOT EXISTS servers (
    token        TEXT PRIMARY KEY,
    unique_token TEXT NOT NULL DEFAULT '',
    steam_id     TEXT NOT NULL DEFAULT '',
    server_addr  TEXT NOT NULL DEFAULT '',
    first_seen   TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS logs (
    id            BIGSERIAL PRIMARY KEY,
    server_token  TEXT NOT NULL REFERENCES servers(token),
    game_map      TEXT NOT NULL DEFAULT '',
    started_at    TEXT NOT NULL DEFAULT '',  -- CS2 X-Timestamp of the first chunk
    start_offset  BIGINT NOT NULL,
    last_offset   BIGINT NOT NULL,
    gap_bytes     BIGINT NOT NULL DEFAULT 0,
    chunk_count   BIGINT NOT NULL DEFAULT 0,
    game_state    TEXT NOT NULL DEFAULT '',
    team_ct       TEXT NOT NULL DEFAULT '',
    team_t        TEXT NOT NULL DEFAULT '',
    score_ct      INT NOT NULL DEFAULT 0,
    score_t       INT NOT NULL DEFAULT 0,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_activity TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS logs_server_activity ON logs (server_token, last_activity DESC);
CREATE INDEX IF NOT EXISTS logs_activity ON logs (last_activity DESC);

CREATE TABLE IF NOT EXISTS chunks (
    log_id       BIGINT NOT NULL REFERENCES logs(id) ON DELETE CASCADE,
    begin_offset BIGINT NOT NULL,
    end_offset   BIGINT NOT NULL,
    data         BYTEA NOT NULL,
    cs2_time     TEXT NOT NULL DEFAULT '',
    game_state   TEXT NOT NULL DEFAULT '',
    team_ct      TEXT NOT NULL DEFAULT '',
    team_t       TEXT NOT NULL DEFAULT '',
    score_ct     INT NOT NULL DEFAULT 0,
    score_t      INT NOT NULL DEFAULT 0,
    tick_start   BIGINT NOT NULL DEFAULT 0,
    tick_end     BIGINT NOT NULL DEFAULT 0,
    received_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (log_id, begin_offset)
);

CREATE TABLE IF NOT EXISTS receivers (
    id            BIGSERIAL PRIMARY KEY,
    name          TEXT NOT NULL,
    url           TEXT NOT NULL,
    delay_seconds INT NOT NULL DEFAULT 0,
    enabled       BOOLEAN NOT NULL DEFAULT true,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- How far each receiver has been sent each log.
CREATE TABLE IF NOT EXISTS receiver_cursors (
    receiver_id BIGINT NOT NULL REFERENCES receivers(id) ON DELETE CASCADE,
    log_id      BIGINT NOT NULL REFERENCES logs(id) ON DELETE CASCADE,
    position    BIGINT NOT NULL,
    last_error  TEXT NOT NULL DEFAULT '',
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (receiver_id, log_id)
);

-- Single row: which instance currently runs the forwarders.
CREATE TABLE IF NOT EXISTS cluster_state (
    id               INT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    forwarder_leader TEXT NOT NULL DEFAULT '',
    leader_since     TIMESTAMPTZ,
    leader_heartbeat TIMESTAMPTZ
);
INSERT INTO cluster_state (id) VALUES (1) ON CONFLICT DO NOTHING;
