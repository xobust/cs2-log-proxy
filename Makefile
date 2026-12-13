.PHONY: dev db test web build up down chaos sim verify

DB_URL ?= postgres://cs2:cs2@localhost:5432/cs2?sslmode=disable

db:            ## start Postgres only
	docker compose up -d --wait postgres

dev: db        ## run one proxy locally against the compose Postgres
	DATABASE_URL="$(DB_URL)" go run ./cmd/proxy

web:           ## run the Vite dev server (proxies API to :8081)
	cd web && npm run dev

test: db       ## unit + Postgres integration tests with the race detector
	TEST_DATABASE_URL="$(DB_URL)" go test -race -count=1 ./...
	cd web && npm run build

up:            ## full stack: postgres, 2 proxies, load balancer (:8088), mock receiver (:9090)
	docker compose up -d --build --wait

down:
	docker compose down

chaos:         ## failover experiment: kill proxies while simulated servers send logs
	scripts/chaos-test.sh

sim:           ## send simulated logs to the stack
	docker compose run --rm sim run -target http://lb:8080/ingest -out /out -servers 10

verify:
	docker compose run --rm sim verify -manifest /out/manifest.json -proxy http://lb:8080 -receiver http://mockreceiver:9090
