# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

Webhook-broker is a Pub/Sub message broker that operates over HTTP. It's designed to simplify inter-service communication in systems with SOA or microservice architecture. The broker guarantees at-least-once delivery of messages between producers and consumers.

Key concepts:
- **Channel**: A broadcast highway for messages
- **Producer**: System generating messages to broadcast to a channel
- **Consumer**: System registered to listen for messages on a channel
- **Message**: Payload to be delivered from producer to consumer
- **DeliveryJob**: Represents the task of delivering a message to a specific consumer

## Development Commands

### Building the Project

```bash
# Install dependencies and build tools
make dep-tools

# Download/vendor dependencies
make deps

# Run tests
make test

# Run time-optimized tests
make time-test

# Run CI tests (with -short flag)
make ci-test

# Build the project
make build

# Clean build artifacts
make clean

# Full build process (clean, install deps, run tests, build)
make all

# Build Docker image
make build-docker-image

# Run integration tests
make itest

# Stop integration test containers
make itest-down
```

### Docker Setup

```bash
# Start MySQL
docker-compose up -d mysql

# Start the broker (after MySQL is ready)
docker-compose up broker

# Sample curl command to test
curl -v localhost:18181/channel/sample-channel/broadcast -X POST \
  -H "X-Broker-Channel-Token: sample-channel-token" \
  -H "X-Broker-Producer-Token: sample-producer-token" \
  -H "X-Broker-Producer-ID: sample-producer" \
  -H "Content-Type: application/json" \
  --data '{"test": "Hello World!"}'
```

### Running with Custom Config

```bash
./webhook-broker -config /path/to/config.cfg
```

## Code Architecture

### Core Components

1. **Storage Layer** (`/storage`)
   - Repository interfaces for persistence
   - SQL implementation of repositories
   - Data models for core entities

2. **Controllers** (`/controllers`)
   - HTTP API endpoints for all operations
   - Authentication and validation logic

3. **Dispatcher** (`/dispatcher`)
   - Message dispatch and delivery logic
   - Job queue and worker management

4. **Configuration** (`/config`)
   - Configuration loading and validation
   - Default configuration values

5. **Scheduler** (`/scheduler`)
   - Scheduled message delivery management
   - Periodic checking of messages due for delivery

6. **Prune** (`/prune`)
   - Message pruning and archiving functionality

### Key Workflows

1. **Message Broadcasting**:
   - Producer sends message to `/channel/{channelId}/broadcast`
   - Message is stored in database
   - Dispatcher enqueues delivery jobs for each consumer
   - Workers process jobs and deliver messages to consumers

2. **Consumer Types**:
   - **Push Consumers**: Broker pushes messages to consumer's callback URL
   - **Pull Consumers**: Consumer pulls messages via API endpoints

3. **Message and Job Lifecycle**:
   - Messages can be in ACKNOWLEDGED or DISPATCHED state
   - Jobs can be in QUEUED, INFLIGHT, DELIVERED, or DEAD state

4. **Job Status Integer Values (CAUTION)**:
   - The `JobStatus` iota in `storage/data/job.go` starts after `deliverJobLockPrefix` in the same const block, so iota=0 is consumed by the string constant
   - Actual DB values: QUEUED=1001, INFLIGHT=1002, DELIVERED=1003, DEAD=1004
   - **EXTREME CAUTION**: Never reorder, insert, or remove constants in this const block — the iota values map directly to production database rows. Changing the order silently shifts all status integers, corrupting query results and state transitions across millions of jobs. Always use the Go constants, never hardcoded integers.

4. **Scheduled Messages**:
   - Messages can be scheduled for future delivery using the `X-Broker-Scheduled-For` header
   - Scheduler service periodically checks for messages due for delivery
   - When scheduled time is reached, messages are dispatched through normal flow

## Architecture Notes for Future Feature Development

When implementing new features in webhook-broker, follow these architectural patterns:

### Important Note on Generated Files

NEVER edit wire_gen.go files directly as they are auto-generated. Instead:
- Make changes to the injector sets, provider functions, or wire.go files
- Run the wire tool to regenerate wire_gen.go
- Generated files should only be modified by their respective generation tools

### Adding a New Entity

1. **Database Schema**:
   - Create migration files in `/migration/sqls/` with proper sequencing
   - Include necessary indices and foreign key constraints
   - Migration file should have both `.up.sql` and `.down.sql` versions

2. **Data Model**:
   - Define model struct in `/storage/data/` directory
   - Include `BasePaginateable` for common fields (ID, created/updated timestamps)
   - Implement `QuickFix()` and `IsInValidState()` methods
   - Define appropriate enum types for status fields with string conversions

3. **Repository Layer**:
   - Define repository interface in `/storage/dataaccess.go`
   - Implement in dedicated file (e.g., `/storage/entitynamerepo.go`)
   - Add getter to `DataAccessor` interface
   - Implement getter in `RelationalDBDataAccessor`
   - Update `RDBMSStorageInternalInjector` wire set in `storage/rdbms.go`
   - Add field to `RelationalDBDataAccessor` struct

4. **Controller Layer**:
   - Create controller(s) in `/controllers/` directory
   - Implement appropriate HTTP methods (Get, Post, Put, Delete) as needed
   - Add to `Controllers` struct in `router.go`
   - Add to `ControllerInjector` wire set
   - Include in `setupAPIRoutes` function

5. **Background Services**:
   - Create new package similar to `/dispatcher` if needed
   - Implement lifecycle methods (Start/Stop)
   - Add service to `HTTPServiceContainer` in `main.go`
   - Handle graceful startup/shutdown

### Dependency Injection

1. **Wire Integration**:
   - Follow existing patterns in `wire.go` and `wire_gen.go`
   - Add components to appropriate wire sets
   - Keep field names consistent between structs and wire sets
   - Create provider functions as needed

2. **Controller Registration**:
   - Update `Controllers` struct in `router.go`
   - Add to `ControllerInjector` wire set
   - Add controller initialization in wire generation chain

3. **Repository Integration**:
   - Update `RDBMSStorageInternalInjector` in `storage/rdbms.go`
   - Add necessary provider functions
   - Ensure field names match exactly in wire struct annotations

### Testing Requirements

1. **Unit Tests**:
   - Create `_test.go` files for all new components
   - Follow existing test patterns (setup, execution, assertions)
   - Use mocks where appropriate
   - Test edge cases and error conditions

2. **Integration Tests**:
   - Extend the integration test suite in `/integration-test/main.go`
   - Add test function to `main()` to be executed with other tests
   - Verify end-to-end functionality
   - Include appropriate error case testing

3. **Mock Generation**:
   - Create mocks for interfaces in `/storage/mocks/` or similar directories
   - Use mocks for unit testing controllers and services

These patterns should be followed for all new features to maintain consistency with the existing architecture.

## DLQ Observability

The DLQ (Dead Letter Queue) observability feature provides visibility into dead jobs across consumers.

### Components

- **`dlq_summary` table** (migration 000012): Stores per-consumer dead job counts with `consumerId` (PK), `consumerName`, `channelId`, `channelName`, `dead_count`, `last_checked_at`. Foreign key references consumer table.
- **`DLQSummaryRepository`** (`storage/dlqsummaryrepo.go`): CRUD for the summary table — `GetAll`, `GetLastCheckedAt`, `UpsertCounts` (additive), `DecrementCount` (floor at 0), `BootstrapCounts` (full recount).
- **Background updater** (`dlq/updater.go`): Lock-based service (same pattern as scheduler) that periodically updates `dlq_summary`. Uses `DLQSummaryLock` for distributed mutex. On first run, bootstraps full counts; subsequently does incremental counts since last checkpoint.
- **Config**: `[dlq]` INI section, key `summary-update-interval-seconds` (default 600 = 10 minutes). Interface: `config.DLQConfig`.

### API Endpoints

- **`GET /dlq-status`**: Returns JSON `{"consumers": [{channelId, channelName, consumerId, consumerName, deadCount}]}` — aggregated dead job counts.
- **`DELETE /channel/{channelId}/consumer/{consumerId}/dlq`**: Purges all dead jobs for a consumer (requires channel + consumer tokens). Only deletes jobs where `retryAttemptCount >= maxRetry`. Returns `{"deletedCount": N}`.
- **`DELETE /channel/{channelId}/consumer/{consumerId}/job/{jobId}`**: Deletes a single dead job (requires channel + consumer tokens). Returns 204 on success, 404 if not dead or retry not exhausted.

### Consistency

- Requeue and delete operations decrement `dlq_summary.dead_count` via `DLQSummaryRepository.DecrementCount`.
- `RequeueDeadJobsForConsumer` and `RequeueDeadJob` return `(int64, error)` — rows affected for summary updates.
- Prometheus gauge `dead_job_count` (labels: `channel`, `consumer`) is updated by the background updater and decremented by requeue/delete controllers.

## Dispatch Pause and Job Parking

Pause delivery per consumer or globally while broadcasts keep being accepted. Tech spec: `docs/tech-specs/dispatch-pause-spec.md`; runbook: `docs/runbooks/dispatch-pause.md`.

### Components

- **`dispatch_pause` table** (migration 000014): one row per paused scope; `scope` is `'__global__'` or the internal `consumer.id`. Deleting the row resumes. Repository: `DispatchPauseRepository` (`storage/dispatchpauserepo.go`).
- **`job_parking` table** (migration 000014): jobs of paused consumers live here instead of `job`, so the retry worker never scans them. A job is in exactly one of `job` or `job_parking`; the job `id` is kept across park/drain. Repository: `JobParkingRepository` (`storage/jobparkingrepo.go`).
- **Virtual `JobParked` status (1100)**: lives in its own const block in `storage/data/job.go` and is never persisted to `job.status`. Do not add it to (or reorder) the persisted `JobStatus` iota block.
- **Hand-out is gated in SQL**: `MarkJobInflight` / `MarkDeadJobAsInflight` refuse when the job's consumer is effectively paused, so a pause takes effect immediately on every node. `MarkJobInflight` also requires the retry attempt count to match (per-consumer lanes), so keep both conditions if it changes.
- **`dispatcher.PauseRegistry`**: per-node snapshot of pauses (refreshed every `registry-refresh-interval-seconds`). Optimisation only — used to park at dispatch, skip enqueue and re-park; never the authority.
- **`parking.Drainer`**: every node polls for consumers with parked jobs that are no longer paused; the holder of the renewable `job-parking-drainer` lock moves pages (delete-first, one transaction per page) oldest first and hands them to the cluster via `POST /_internal/jobs/enqueue` on `[broker] retrigger-base-endpoint`.
- **Config**: `[dispatch-pause]` (`config.DispatchPauseConfig`, `config/dispatch_pause_config.go`).

### API Endpoints

- **`PUT|GET|DELETE /channel/{channelId}/consumer/{consumerId}/dispatch-pause`**: consumer pause (channel + consumer tokens; push and pull consumers).
- **`PUT|DELETE /dispatch-pause`**, **`GET /dispatch-pauses`**: global pause and listing (`X-Broker-Admin-Token`; all three return 404 without a configured admin token).
- **`POST /channel/{channelId}/consumer/{consumerId}/purge`**: deletes all of the consumer's jobs from `job` and `job_parking` in committed batches (`DeliveryJobRepository.PurgeJobsForConsumer`) so the consumer can be deleted; requires the consumer's own dispatch pause (409 otherwise) and decrements `dlq_summary` / `dead_job_count` by the DEAD jobs removed. `DELETE` consumer stays a single-row delete and returns 409 (`storage.ErrConsumerHasJobs`) while jobs remain.
- **`POST /_internal/jobs/enqueue`**: internal hand-off target (admin token, HMAC-signed when gateway auth is on).
- Pull consumers: `queued-jobs` returns an empty list with `X-Broker-Dispatch-Paused: true` and `QUEUED/DEAD → INFLIGHT` answers 409 while paused.

### Rules

- Prune candidates exclude messages with parked jobs, and `job_parking.messageId` is `ON DELETE RESTRICT`. Keep both if the prune query changes.
- Do not pause anything until every broker node and the pruner run a version with this feature.

## Admin Token Enforcement

`controllers.AdminAuth` (`controllers/adminauth.go`) reuses `[dispatch-pause] admin-token` (`X-Broker-Admin-Token`). Enforcement is opt-in through `[dispatch-pause] admin-token-required-for-management` (default `false`; `true` without `admin-token` is a config error). It is a separate switch because dispatch pause needs the token (global pause, HTTP hand-off), and setting it must not lock out management clients that don't send it yet.

- When enforcement is on, `AdminAuth.Allow` gates `PUT` channel, producer and consumer, `DELETE` consumer, consumer purge, DLQ purge and dead-job delete (401 without it). The destructive job endpoints still check the channel and consumer tokens as well.
- `AdminAuth.CanSeeTokens` blanks `Token` in channel, producer and consumer responses and in `/_status` seed data (including `DataHash`, which embeds the serialised seed data) unless the request carries the token. `/_status` itself stays open for health checks.
- While it is off (and for a nil `*AdminAuth`, as in most controller tests) everything stays open as before, and `NewAdminAuth` logs a startup warning.
- Operational endpoints are unaffected: broadcast, pull-consumer job APIs, requeue and consumer dispatch-pause use the channel and producer/consumer tokens only.
- Not gated, even with enforcement on: message reads (`GET /channel/{channelId}/messages`, `/messages-status`, `/message/{messageId}` (payload and headers), `/scheduled-message/{messageId}` and `GET /channel/{channelId}/consumer/{consumerId}/dlq`) check no token at all. Gating them is an open follow-up.
- Every integration-test broker config sets the admin token and `admin-token-required-for-management=true`, so the suite runs with enforcement on; the shared tester client sends the token (`adminTokenTransport`), and `integration-test/adminauth.go` checks enforcement with a plain client.

## Gateway Authentication (HMAC)

Optional HMAC-SHA256 request authentication for public-facing deployments.

### Configuration

`[gateway-auth]` INI section: `mode` (`none`|`hmac`), `hmac-shared-secret` (base64), `hmac-timestamp-tolerance-seconds` (default 300), `auth-exempt-paths` (default `/_status,/metrics,/debug/pprof/`).

Interface: `config.GatewayAuthConfig`. Middleware: `controllers.NewHMACMiddleware`.

### Signature Format

Header: `X-Broker-Signature: t={unix_timestamp},v1={hex_hmac_sha256}`
Signing payload: `{timestamp}.{request_body}`
Secret is base64-decoded before use as HMAC key.

### Middleware Chain Position

`Logger → Request ID → Access Log (wraps response) → HMAC Middleware → Router → Controller`

Access log handler wraps around HMAC middleware so that 401/403 rejections are recorded with request IDs.

## AI-Generated Code Guidelines

When AI agents (like Claude) generate code for this project, the code should be properly formatted according to these guidelines:

1. **Code Attribution**: Always include an attribution comment at the end of the file or significant code block:
   ```go
   // Generated with assistance from Claude AI
   ```

2. **Code Style**:
   - Follow Go idioms and conventions
   - Use consistent naming with the rest of the codebase
   - Avoid unnecessary comments that don't add value
   - Maintain proper indentation (tabs for Go code)
   - Organize imports according to standard Go practices

3. **Documentation**:
   - Include proper godoc-style comments for exported functions and types
   - Document complex logic with concise, clear comments
   - Ensure error handling is properly documented

4. **Error Handling**:
   - Always handle errors appropriately
   - Use existing error patterns from the codebase
   - Do not suppress errors or use empty catch blocks

5. **Testing**:
   - Include unit tests for all new functionality
   - Follow the existing test patterns in the codebase
   - Ensure test coverage for edge cases and error conditions

AI agents should focus on code quality and consistency with existing patterns rather than adding explanatory comments about what the code does unless specifically requested.