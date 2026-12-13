#!/usr/bin/env bash
# Failover experiment: run simulated CS2 servers against two proxy replicas
# behind a round-robin load balancer, kill replicas at random while logs are
# flowing, then verify every match was stored and forwarded byte for byte.
#
#   scripts/chaos-test.sh [servers] [match-seconds] [matches]
set -euo pipefail
cd "$(dirname "$0")/.."

SERVERS=${1:-20}
DURATION=${2:-45}
MATCHES=${3:-2}
LB_PORT=${LB_PORT:-8088}
export LB_PORT
CHAOS_SECONDS=$(( DURATION * MATCHES + 10 ))

log() { printf '\033[1;34m==>\033[0m %s\n' "$*"; }

log "Building and starting postgres, 2 proxies, load balancer, mock receiver"
docker compose --profile tools build --quiet
docker compose up -d --wait postgres proxy1 proxy2 lb mockreceiver >/dev/null
for _ in $(seq 1 60); do curl -sf "localhost:${LB_PORT}/readyz" >/dev/null && break; sleep 1; done

log "Resetting state"
docker compose exec -T postgres psql -U cs2 -q -c \
  "TRUNCATE servers, instances, logs, chunks, receivers, receiver_cursors, receiver_servers, receiver_logs CASCADE" >/dev/null
curl -sf -XPOST localhost:9090/reset >/dev/null
curl -sf -XPOST "localhost:${LB_PORT}/api/v1/receivers" \
  -d '{"name":"mock receiver","url":"http://mockreceiver:9090/ingest"}' >/dev/null
rm -rf sim-out && mkdir -p sim-out

chaos() {
  local end=$(( $(date +%s) + CHAOS_SECONDS )) kills=0
  sleep 5
  while [ "$(date +%s)" -lt "$end" ]; do
    local victim="proxy$(( RANDOM % 2 + 1 ))" signal
    if (( RANDOM % 3 == 0 )); then signal=SIGTERM; else signal=SIGKILL; fi
    log "CHAOS: $signal $victim"
    docker compose kill -s "$signal" "$victim" >/dev/null 2>&1 || true
    kills=$((kills + 1))
    sleep $(( RANDOM % 4 + 2 ))
    docker compose start "$victim" >/dev/null 2>&1 || true
    sleep $(( RANDOM % 6 + 3 ))
  done
  log "CHAOS: done after $kills kills"
  docker compose start proxy1 proxy2 >/dev/null 2>&1 || true
}

log "Starting chaos for ${CHAOS_SECONDS}s"
chaos &
CHAOS_PID=$!
trap 'kill $CHAOS_PID 2>/dev/null || true; docker compose start proxy1 proxy2 >/dev/null 2>&1 || true' EXIT

log "Simulating ${SERVERS} servers × ${MATCHES} matches × ${DURATION}s"
docker compose run --rm --quiet-pull sim run -target http://lb:8080/ingest -out /out \
  -servers "$SERVERS" -matches "$MATCHES" -duration "${DURATION}s" -lost-ack 0.02

wait $CHAOS_PID || true

log "Verifying stored and forwarded logs"
docker compose run --rm --quiet-pull sim verify -manifest /out/manifest.json \
  -proxy http://lb:8080 -receiver http://mockreceiver:9090 -wait 90s

log "Forwarder leader history (from proxy logs)"
docker compose logs proxy1 proxy2 2>/dev/null | grep -E "became forwarder leader|lost forwarder leadership" | tail -10 || true
