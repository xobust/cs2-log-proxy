# CS2 log proxy (experiment)

Receives Counter-Strike 2 HTTP logs (`logaddress_add_http`), stores them in
Postgres, forwards them to any number of downstream receivers, and shows them
live in a web UI.

The point of the experiment: **any proxy instance can die at any moment
without losing or duplicating a byte of any log.**

## How it stays correct

```
 CS2 servers ──HTTP──▶ load balancer ──▶ proxy × N (stateless, same binary)
                                              │
                         Postgres: servers, logs, chunks, receiver cursors,
                         forwarder leader lock, LISTEN/NOTIFY for live UI
```

- **Ack after commit.** A chunk gets `200 OK` only after its transaction
  commits. CS2 sends one chunk at a time and retries a failed send from the
  same offset (with more data appended), so a dead instance only looks like a
  failed request, and the retry lands on a healthy one.
- **One writer per server.** Ingest upserts the server's row first. That row
  lock is held until commit, so retries racing on different instances are
  serialised by Postgres, not by in-memory locks.
- **Retries are detected by content.** A chunk that overlaps stored data is
  compared byte for byte. Matching bytes are a retry, so only the new tail is
  stored. Different bytes mean a new log (for example a map change restarting
  at offset 0). Rules: [`internal/ingest/decide.go`](internal/ingest/decide.go).
- **Forwarding has a leader.** One instance holds a Postgres advisory lock and
  runs forwarding. If it dies, Postgres drops the lock with the connection and
  another instance takes over. Each (receiver, log) pair has a cursor that only
  moves after the receiver answers 2xx, through a compare-and-set, so a stale
  leader can't move it. A server's logs are forwarded one at a time, in order.
- **Live UI across instances.** Ingest sends `NOTIFY` inside its transaction,
  and every instance relays the events to its websocket clients.

## Quick start

Requires Docker and [Task](https://taskfile.dev) (`brew install go-task`; the
`task` formula is Taskwarrior, a different program), plus Go 1.25+ and Node 22+ for local development.

```sh
task up        # postgres, 2 proxies, Caddy LB on :8088, mock receiver on :9090
open http://localhost:8088
task sim       # send logs from 10 simulated CS2 servers
task chaos     # the failover experiment (below)
task down
```

Point a real CS2 server at it with
`logaddress_add_http "http://<host>:8088/ingest"`.

### Failover experiment

`task chaos` (or `task chaos -- [servers] [match-seconds] [matches]`)
does the following:

1. Starts the stack and registers the mock receiver, which fails 5% of
   requests on purpose.
2. Runs simulated CS2 servers through the round-robin load balancer. Like CS2,
   they retry from the same offset and sometimes lose acks.
3. Kills a random proxy every few seconds with SIGKILL or SIGTERM, and restarts it.
4. Checks that every match the simulator sent is **byte-identical** in Postgres
   and at the mock receiver.

Example result: 20 servers × 2 matches, 10 kills, 34 failed requests,
43 lost acks → `stored_ok=40 forwarded_ok=40 RESULT: PASS`.

### Local development

```sh
task db                      # Postgres only
task dev                     # proxy on :8081 with go run
task web                     # Vite dev server on :5173, proxies /api and /ws to :8081
task test                    # Go tests (-race, including Postgres integration tests) + web build
go run ./cmd/cs2sim run -target http://localhost:8081/ingest -servers 5
go run ./cmd/cs2sim verify -proxy http://localhost:8081
```

## Servers, games and receivers

- A **server** is identified by `X-Server-Unique-Token`, a hash of the CS2
  convar `logaddress_token_secret`, so it stays the same across restarts.
  Servers are added automatically on their first log, or ahead of time on the
  Servers page. Each boot of a server is an *instance*
  (`X-Server-Instance-Token`), and per-chunk locking is per instance. Give
  every server its own secret: servers without one may all send the same
  token and be grouped together.
- A **game** is one log. Games can be named.
- A **receiver** gets all games, games from chosen servers, or only games
  added by hand. Games can be added by hand in any mode, and are then sent
  from the start.

## Configuration (environment)

| Variable | Default | |
|---|---|---|
| `DATABASE_URL` | `postgres://cs2:cs2@localhost:5432/cs2?sslmode=disable` | |
| `LISTEN_ADDR` / `PORT` | `:8081` | `PORT` wins (Cloud Run) |
| `INSTANCE_ID` | hostname | shown in the UI and logs |
| `ALLOWED_UNIQUE_TOKENS` | empty: allow all | comma-separated `X-Server-Unique-Token` values |
| `ALLOWED_ORIGINS` | same origin | extra websocket origins, `*` for any |
| `MAX_CHUNK_BYTES` | `1048576` | |
| `FORWARDING` | `true` | `false` to never run forwarders on this instance |
| `WEB_DIR` | `web/dist` | built UI |

## API

| | |
|---|---|
| `POST /ingest` | CS2 log chunks (`/api/logs` also accepted) |
| `GET /api/v1/logs`, `/api/v1/logs/{id}`, `/api/v1/logs/{id}/raw?from=` | games (logs) |
| `PATCH /api/v1/logs/{id}` `{"name"}` | name a game |
| `GET /api/v1/logs/{id}/receivers` | which receivers get a game, and why |
| `GET/POST /api/v1/servers`, `GET/PUT/DELETE /api/v1/servers/{id}`, `GET /api/v1/servers/{id}/logs` | servers |
| `GET /api/v1/instances/{token}/logs` | one server process's logs in order |
| `GET/POST /api/v1/receivers`, `PUT/DELETE /api/v1/receivers/{id}` | receivers (`mode`: `all`, `servers` + `server_ids`, `manual`) |
| `PUT/DELETE /api/v1/receivers/{id}/logs/{logId}` | add or remove a game by hand |
| `GET /api/v1/stats` | counters and forwarder leader |
| `GET /ws` | live events: subscribe to `logs` or `log:<id>` |
| `GET /healthz`, `/readyz` | liveness and readiness (readiness fails while draining) |

## Layout

```
cmd/proxy          the proxy
cmd/cs2sim         CS2 server simulator + byte-for-byte verifier
cmd/mockreceiver   downstream receiver that rebuilds logs and flags anomalies
internal/ingest    pure chunk-placement rules (unit tested)
internal/store     Postgres schema and queries (integration tested)
internal/forward   leader election and forwarding workers
internal/live      websocket hub fed by LISTEN/NOTIFY
internal/api       HTTP handlers
web/               React + Vite + Tailwind + shadcn/ui
```

## Known limits / next steps

- The CS2 retry behaviour the simulator models (resend from the same offset
  with more data) is inferred. Check it against a real server capture.
- A receiver gets logs created after it was added, and only logs active in the
  last 24 hours.
- Every chunk is a Postgres transaction. That's fine for hundreds to low
  thousands of servers. Past that, see the partitioned (Kafka) design in the plan.
- Not built yet: auth for the UI and API, Prometheus metrics, retention, and a
  simulator page in the UI.
