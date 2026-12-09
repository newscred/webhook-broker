# Changelog

This contains all the release of the project from oldest to newest.

## Unreleased

### New Features

- Dispatch pause with job parking ([tech spec](docs/tech-specs/dispatch-pause-spec.md), [runbook](docs/runbooks/dispatch-pause.md))
  - Pause delivery per consumer (`PUT|GET|DELETE /channel/{channelId}/consumer/{consumerId}/dispatch-pause`) or globally (`PUT|DELETE /dispatch-pause`, `GET /dispatch-pauses`) while broadcasts keep being accepted
  - Jobs of paused consumers are parked in a new `job_parking` table; retries are never used up and the retry worker never scans them
  - On resume a single drainer moves parked jobs back oldest first and hands them to the cluster through the load-balanced `retrigger-base-endpoint`
  - Pull consumers see an empty `queued-jobs` list with `X-Broker-Dispatch-Paused: true` and get 409 for hand-out transitions while paused
  - New metrics: `dispatch_paused`, `parked_job_count`, `parked_jobs_total`, `drained_jobs_total`, `handoff_requests_total`, `handoff_failures_total`
- Prune never removes messages that still have parked jobs
- `POST /channel/{channelId}/consumer/{consumerId}/purge` deletes all of a dispatch-paused consumer's jobs (`job` and `job_parking`, in committed batches of 5000) so it can then be deleted; returns `{"deletedCount": N}` ([runbook](docs/runbooks/dispatch-pause.md#remove-a-consumer-that-still-has-jobs))

### Security

- New opt-in `[dispatch-pause] admin-token-required-for-management` (default `false`, needs `admin-token`). When on, `X-Broker-Admin-Token` is required to create, update or delete channels, producers and consumers (`PUT /channel/{channelId}`, `PUT /producer/{producerId}`, `PUT|DELETE /channel/{channelId}/consumer/{consumerId}`) and for consumer purge, DLQ purge and dead-job delete. These endpoints previously accepted anyone who could reach the broker: anyone could subscribe a new consumer to any channel, or redirect an existing consumer's callback URL
- When it is on, `GET /channel/{channelId}`, `GET /producer/{producerId}`, `GET /channel/{channelId}/consumer/{consumerId}` and `/_status` return empty tokens unless the request carries the admin token. `/_status` stays open for health checks
- While it is off, all of the above behave as before and the broker logs a startup warning. It is separate from `admin-token` so that setting the token for dispatch pause (global pause, HTTP hand-off) does not lock out management clients
- Token mismatches on broadcast and pull-consumer endpoints no longer log the expected and presented token values
- **Still unauthenticated, even with the flag on:** message reads (`GET /channel/{channelId}/messages`, `/messages-status`, `/message/{messageId}` (payload and headers), `/scheduled-message/{messageId}` and `GET /channel/{channelId}/consumer/{consumerId}/dlq`) check no token, so anyone who can reach the broker can read message payloads. Consumer dispatch-pause still needs only the channel and consumer tokens. Gating these is a follow-up

### Configuration Changes

- Added `[dispatch-pause]` section: `admin-token`, `admin-token-required-for-management`, `registry-refresh-interval-seconds`, `drain-interval-seconds`, `drain-page-size`, `handoff-mode`, `handoff-lease-seconds`, `handoff-timeout-seconds`, `handoff-max-attempts`, `handoff-concurrency`, `handoff-high-water-mark`, `handoff-local-fallback` (see [configuration](docs/configuration.md))
- `[broker] retrigger-base-endpoint` is now used as the hand-off target; point it at the load balancer in clustered deployments

### Upgrade Notes

- Migration `000014` adds two new, empty tables (instant)
- Do not pause anything until every broker node and the prune job run this version
- Before turning on `admin-token-required-for-management`, make every client that manages channels, producers or consumers (e.g. configuration management) send `X-Broker-Admin-Token`; once it is on, their `PUT`s get `401` and their `GET`s see empty tokens

### Bug Fixes

- SQLite duplicate-key errors from `go-sqlite3` are now recognised, so lock conflicts map to `ErrAlreadyLocked`
- `DELETE /channel/{channelId}/consumer/{consumerId}` returns `409 Conflict` instead of `500` when jobs still reference the consumer

## Release `0.2.3`
- Add index to optimize queries filtering by (createdAt, id) on the message table.

## Release `0.2.2`
Bug fix: Webhook broker prune job gets stuck for hours due to MySQL not being able to utilize indexes for the `pruneMessageQuery`

## Release `0.2.1`

### New Features

- Add scheduled message support (Issue #55)
  - Schedule messages for future delivery using X-Broker-Scheduled-For header
  - API for listing and retrieving scheduled messages
  - Enhanced status reporting with scheduled message counts
  - Configuration options for scheduler behavior

### Configuration Changes

- Added [scheduler] section with the following options:
  - scheduler-interval-ms: How frequently to check for due messages (default: 5000ms)
  - min-schedule-delay-minutes: Minimum required delay for scheduled messages (default: 2 minutes)
  - scheduler-batch-size: Maximum scheduled messages to process per iteration (default: 100)

## Release `0.2.0`

This includes all issues with milestone [v0.2](https://github.com/newscred/webhook-broker/issues?q=is%3Aissue%20state%3Aclosed%20milestone%3Av0.2).

## Release `0.1.2`

[Bug - 104](https://github.com/newscred/webhook-broker/issues/104) - webhook-broker fails to dispatch with ambiguous error

## Release `0.1.1`

Hot fix: [Issue](https://github.com/newscred/webhook-broker/issues/83) - Fix update Channel, Producer and Consumer Web APIs to work as expected

## Release `0.1.0`

This includes all issues with milestone [v0.1](https://github.com/newscred/webhook-broker/issues?q=is%3Aissue+milestone%3Av0.1). It is the first release so no upgrade note applicable.
