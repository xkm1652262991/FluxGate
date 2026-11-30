# FluxGate

High-concurrency, multi-tenant LLM API Gateway and observability platform built in Go & Next.js.

FluxGate addresses key architectural bottlenecks observed in naive proxy gateways under high streaming concurrency:
- **Two-phase atomic quota accounting (`Reserve / Settle / Release`) + Orphan Reconciler** via Redis + Lua, eliminating TOCTOU race overdrafts and lost frozen funds on gateway crash.
- **Streaming-aware Peak-EWMA + P2C Load Balancing & 3-tier Semantic Circuit Breaking** (`401/402` hard trip, `429 Retry-After` cooldown, `5xx`/slow-TTFT sliding window half-open probe).
- **Multi-dimensional distributed rate limiting** (In-flight SSE stream cap, $O(1)$ weighted sliding-window RPM, delayed-refill TPM).
- **Partition-ordered Kafka billing pipeline** with local disk WAL fallback and idempotent batch MySQL persistence.

See [`docs/platform-design.md`](docs/platform-design.md) for the iterative master architecture & product design document, and [`docs/tech-spec.md`](docs/tech-spec.md) for low-level Redis Lua contracts.

## Repository Layout

```text
FluxGate/
├── benchmarks/          # k6 load script & benchmark references
├── cmd/
│   ├── fluxgate/        # Gateway server entrypoint
│   ├── mock-upstream/   # Programmable SSE & chaos target server
│   └── bench-suite/     # Pure-Go load & chaos verification runner (Experiments A1/A2/B/C)
├── docs/
│   ├── platform-design.md          # Master enterprise architecture & iterative design baseline
│   ├── tech-spec.md                # Low-level architecture & Redis Lua contract specification
│   ├── stage7-dev-guide.md         # Stage 7 reliability, observability & multimodal guide
│   ├── stage8-multicloud-models.md # Stage 8 multi-cloud & model catalog design
│   ├── roadmap-todo.md             # Deferred enhancements & architecture extension hooks
│   ├── benchmark-report.md         # Measured benchmark & chaos recovery report
│   └── interview-guide.md          # Resume bullets & technical defense guide
├── internal/
│   ├── config/          # YAML + environment configuration loader
│   ├── domain/          # Core entities, OpenAI error envelope, subsystem contracts
│   ├── mockupstream/    # OpenAI & Anthropic SSE simulator with fault injection
│   ├── pkg/             # UUIDv7 generator, API key/AES-GCM crypto, HS256 JWT, slog logger
│   ├── repo/            # In-memory (embedded) and MySQL 8.0 repositories
│   ├── cache/           # L1 + L2 Redis + singleflight + Pub/Sub invalidation
│   ├── adaptor/         # OpenAI / Anthropic / Mock protocol adaptors
│   ├── balancer/        # Peak-EWMA + P2C routing & 3-tier semantic circuit breaker
│   ├── proxy/           # SSE streaming relay proxy & micro-quota pricing
│   ├── billing/         # Partition-ordered Kafka pipeline, local WAL, & embedded batcher
│   ├── control/         # JWT-protected management REST APIs & runtime metrics
│   ├── server/          # HTTP server wiring, Reconciler bootstrap & health probes
│   ├── ratelimit/       # 3D distributed rate limiter (In-flight / RPM / delayed TPM)
│   └── quota/           # Two-phase Reserve/Settle/Release + Orphan Reconciler
├── scripts/lua/         # Embedded Redis Lua scripts (//go:embed)
├── migrations/          # MySQL 8.0 DDL schema & seed data
├── deployments/         # Dockerfile & docker-compose.yml (MySQL + Redis + Kafka KRaft)
└── web/                 # Next.js 15 TypeScript observability console
```

## Quickstart

### 1. Run Tests & Build Binaries

```bash
go mod tidy
go test -v -race ./...
go build -o bin/fluxgate ./cmd/fluxgate
go build -o bin/mock-upstream ./cmd/mock-upstream
```

### 2. Run Locally in Embedded Mode (No External DB Required)

Start the mock upstream and FluxGate in two terminals:

```bash
./bin/mock-upstream -addr :19090 -ttft-ms 80 -tpot-ms 15 -tokens 24
./bin/fluxgate -mode embedded -addr :8080
```

Then administer and test via `curl`:

```bash
# 1) Login as admin
TOKEN=$(curl -s -X POST http://127.0.0.1:8080/api/admin/auth/login \
  -H "Content-Type: application/json" \
  -d '{"username":"admin","password":"fluxgate-admin-dev"}' | jq -r .token)

# 2) Register mock upstream channel
curl -s -X POST http://127.0.0.1:8080/api/admin/channels \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"name":"mock-openai","provider_type":"openai","base_url":"http://127.0.0.1:19090","api_key":"sk-mock","models":["gpt-4o"],"tier_groups":["default"],"priority":10}'

# 3) Issue client API key (tenant_id=1 is seeded Default Workspace)
RAW_KEY=$(curl -s -X POST http://127.0.0.1:8080/api/admin/api-keys \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"tenant_id":1,"name":"dev-key"}' | jq -r .raw_key)

# 4) Stream chat completion through FluxGate
curl -N http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $RAW_KEY" -H "Content-Type: application/json" \
  -d '{"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":"Hello FluxGate!"}]}'
```

### 3. Start Web Console (Next.js 15)

In a third terminal:

```bash
cd web
npm run dev   # On Windows PowerShell: npm.cmd run dev
```

Open `http://localhost:3000`, sign in with `admin` / `fluxgate-admin-dev`, and click **1-Click Bootstrap Demo Topology** on the Dashboard.

### 4. Run Load & Chaos Verification Suite

```bash
go build -o bin/bench-suite ./cmd/bench-suite
./bin/bench-suite -report docs/benchmark-report.md
```

Measured highlights (see [`docs/benchmark-report.md`](docs/benchmark-report.md)):
- **200-VU Anti-Overdraft (2,000 SSE vs 100-budget)**: Naive TOCTOU over-admitted `165/100` (`-2275 mq`); FluxGate strictly admitted **`100/100`** (`0` overdraft, `0` drift).
- **200-VU Throughput vs Sync Row Lock**: **`1506.8 QPS` (`2.71×` speedup)** over single-tenant row-lock baseline (`555.8 QPS`).
- **Slow + 40% 429 Chaos Routing**: Success rate improved `83.7% → 100.0%`, slow-node hit share reduced `32.0% → 3.0%`, global **P95 TTFT reduced by `97.4%` (`610.5ms → 16.0ms`)**.
- **100-Stream Abrupt Crash Recovery**: **`100/100`** orphan reservations reconciled (`0` frozen leak, `0` ledger drift).

### 5. Documentation & Interview Prep

- [`docs/tech-spec.md`](docs/tech-spec.md): Full architecture, MySQL schema & Redis Lua contracts
- [`docs/benchmark-report.md`](docs/benchmark-report.md): Measured load & chaos verification report
- [`docs/interview-guide.md`](docs/interview-guide.md): Resume project bullets & Top 10 technical interview Q&A

### 6. Start Infrastructure via Docker Compose (Linux / Docker Desktop)

```bash
docker compose -f deployments/docker-compose.yml up -d
```
