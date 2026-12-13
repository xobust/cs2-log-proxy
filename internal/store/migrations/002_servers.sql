-- Servers become their own entity, identified by X-Server-Unique-Token (a hash
-- of logaddress_token_secret), which survives restarts. The old per-boot rows
-- keyed by X-Server-Instance-Token become "instances" of a server.
ALTER TABLE servers RENAME TO instances;
ALTER INDEX servers_pkey RENAME TO instances_pkey;

CREATE TABLE servers (
    id           BIGSERIAL PRIMARY KEY,
    unique_token TEXT NOT NULL UNIQUE,
    name         TEXT NOT NULL DEFAULT '',
    auto_added   BOOLEAN NOT NULL DEFAULT true,  -- false: added by a person before it sent logs
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Instances that sent no unique token get a server of their own.
INSERT INTO servers (unique_token, created_at)
SELECT coalesce(nullif(unique_token, ''), 'instance:' || token), min(first_seen)
FROM instances GROUP BY 1;

ALTER TABLE instances ADD COLUMN server_id BIGINT REFERENCES servers(id);
UPDATE instances i SET server_id = s.id
FROM servers s WHERE s.unique_token = coalesce(nullif(i.unique_token, ''), 'instance:' || i.token);
ALTER TABLE instances ALTER COLUMN server_id SET NOT NULL;
CREATE INDEX instances_server ON instances (server_id, last_seen DESC);

ALTER TABLE logs RENAME COLUMN server_token TO instance_token;
ALTER TABLE logs RENAME CONSTRAINT logs_server_token_fkey TO logs_instance_token_fkey;
ALTER INDEX logs_server_activity RENAME TO logs_instance_activity;
ALTER TABLE logs ADD COLUMN server_id BIGINT REFERENCES servers(id);
UPDATE logs l SET server_id = i.server_id FROM instances i WHERE i.token = l.instance_token;
ALTER TABLE logs ALTER COLUMN server_id SET NOT NULL;
ALTER TABLE logs ADD COLUMN name TEXT NOT NULL DEFAULT '';
CREATE INDEX logs_server ON logs (server_id, id);

-- What a receiver gets: every game ('all'), games from chosen servers
-- ('servers'), or only games added by hand ('manual'). Games added by hand
-- are forwarded in every mode.
ALTER TABLE receivers ADD COLUMN mode TEXT NOT NULL DEFAULT 'all'
    CHECK (mode IN ('all', 'servers', 'manual'));

CREATE TABLE receiver_servers (
    receiver_id BIGINT NOT NULL REFERENCES receivers(id) ON DELETE CASCADE,
    server_id   BIGINT NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (receiver_id, server_id)
);

CREATE TABLE receiver_logs (
    receiver_id BIGINT NOT NULL REFERENCES receivers(id) ON DELETE CASCADE,
    log_id      BIGINT NOT NULL REFERENCES logs(id) ON DELETE CASCADE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (receiver_id, log_id)
);
CREATE INDEX receiver_logs_log ON receiver_logs (log_id);
