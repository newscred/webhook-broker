# Configuration

The configuration for Webhook Broker is in [INI format](https://en.wikipedia.org/wiki/INI_file#Format); there are specific sections for specific purpose. They are discussed below in details. A sample configuration file template is [available](../webhook-broker.cfg.template).

## Section - Relational DB Config: `[rdbms]`

This section has configuration for relational database management systems. Currently that is the only supported storage engine for webhook broker.

| Name | Default Value | Description|
| -- | -- | -- |
| dialect | `sqlite3` | Specified the DB driver to use; supported values `sqlite3` and `mysql` |
| connection-url | webhook-broker.sqlite3 | The DB Connection URL; for MySQL please ensure to pass `charset=utf8mb4&collation=utf8mb4_0900_ai_ci&parseTime=true&multiStatements=true` via connection URL |
| connxn-max-idle-time-seconds | 0 | By default idle connections are not recycled ever; if you want them recycled, then specify a idle time to refresh them |
| connxn-max-lifetime-seconds | 0 | By default connections are never cycled regardless of their age; this configuration specifies a TTL for connection before its recycled and refreshed. |
| max-idle-connxns | 30 | Number of connections to keep open at all time |
| max-open-connxns | 100 | Maximum number of connections that could be opened concurrently with DB. Please make sure DB is able to handle the **max connection * number of broker nodes** in action. |

## Section - HTTP Config `[http]`

This section has configuration for the webhook broker's web server service's HTTP specific configuration.

| Name | Default Value | Description|
| -- | -- | -- |
| listener | :8080 | The port the service tries to bind itself to |
| read-timeout | 240 | Read timeout for clients from server |
| write-timeout | 240 | Write timeout for clients to server |

## Section - Log Config `[log]`

This section has configuration for configuring how and where the log output should go; by default its configured to output in console since that is how log is aggregated in the k8s environment.

| Name | Default Value | Description|
| -- | -- | -- |
| filename | "" | Specify a file name, e.g., _"/var/log/webhook-broker.log"_,  to direct log output to it. File will be rolled automatically. Blank means rather have stderr as the output for log. |
| max-file-size-in-mb | 200 | Size of log file to trigger rolling it to a backup and creating new one |
| max-backups | 3 | Maximum number of backups to retain |
| max-age-in-days | 28 | Oldest log back retention period |
| compress-backups | true | Whether backup files are compressed or not |
| log-level | info | Logging level, valid values - debug, info, error and fatal; unrecognized values fall back to info |

## Section - Broker Config `[broker]`

This section contains configuration pertaining to the broker application itself.

| Name | Default Value | Description|
| -- | -- | -- |
| max-message-queue-size | 10,000 | Maximum number of jobs to be queued before blocking dispatcher worker, provided there is memory available choose a high number. |
| max-workers | 200 | Maximum number of workers within this app instance; the lower the number the higher the queue size that would be required |
| max-retry | 5 | Upon delivery attempt failure, how many times will the app retry delivery. Check backoff time to understand the delays between retries |
| rational-delay-in-seconds | 2 | A delay setting to wait, in addition to expected wait period; for example when a consumer connection isn't closed past `timeout + rational delay`, it will be requeued for delivery assuming the connection has gone rogue. |
| retry-backoff-delays-in-seconds | 5,30,60 | Configuration delays between retry attempt; since default retry is 5, the delays in effect would be - `5s`, `30s`, `60s`, `120s`, `180s` respectively |
| recovery-workers-enabled | true | Whether this process will run the 3 recovery workers. Check [basic techspec](./tech-specs/basic-spec.md) for more details about what the recovery workers are responsible for. |
| default-consumer-max-concurrency | 0 | Maximum deliveries this instance runs at once to any one consumer. `0` means no limit beyond `max-workers`. A consumer at its limit waits on its own; the free workers serve the other consumers, so a slow consumer cannot take the whole worker pool. The limit is per instance, so the effective cap is this value times the number of instances. A value that is not a non-negative integer logs a warning and means no limit. |

## Section - Consumer Max Concurrency `[consumer-max-concurrency]`

Optional overrides of `default-consumer-max-concurrency` for single consumers. A key is either `channelID/consumerID` or `consumerID` (matches the consumer ID on every channel, with a separate limit for each channel, so the consumer can get the limit times its number of channels at once); the value is the limit, and `0` removes the limit for that consumer. `channelID/consumerID` wins over `consumerID`. The broker ignores a value that is not a non-negative integer and logs a warning. Wrap a key that contains `:` or `=` in backticks, for example `` `ns:consumer`=2 ``; without them the INI parser splits the key.

```ini
[consumer-max-concurrency]
slow-consumer=4
sample-channel/sample-consumer=10
```

## Section - Consumer Connection Config `[consumer-connection]`

This section contains configuration pertaining to the broker app attempting to deliver to _Consumers_.

| Name | Default Value | Description|
| -- | -- | -- |
| token-header-name | X-Broker-Consumer-Token | The request header name to contain _Consumer Token_ for consumer to validate the soruce of the request. |
| user-agent | Webhook Message Broker | The `User-Agent` header value when connecting to consumer |
| connection-timeout-in-seconds | 30 | Maximum time to provided consumers to finish the processing of the job. Anything more than 30 please consider using something like SQS, RabbitMQ etc. since maintaining long HTTP connection is risky. |

## Section - Scheduler Configuration: `[scheduler]`

This section configures the scheduled message feature, which allows producers to send messages with a future delivery time.

| Name | Default Value | Description |
|---|---|---|
| `scheduler-interval-ms` | 5000 | How frequently (in milliseconds) the scheduler checks for scheduled messages that are due for delivery. Lower values reduce delivery latency but increase database load. |
| `min-schedule-delay-minutes` | 2 | Minimum required delay (in minutes) for scheduled messages. Messages cannot be scheduled less than this time in the future. |
| `scheduler-batch-size` | 100 | Maximum number of scheduled messages to process per scheduler iteration. Limits database load and memory usage during peak periods. |

## Section - Prune Configuration: `[prune]`

This section configures the pruning of delivered messages. Pruning can target a local filesystem and optionally a remote cloud storage service.

| Name | Default Value | Description |
|---|---|---|
| `export-node-name` |  _(empty)_ | A unique identifier for this Webhook Broker instance. Used to distinguish archives when multiple brokers write to the same location.  Included as part of the archive filename in remote storage scenarios. The resulting path looks like: `{remote-export-url or export-path}/{remote-file-prefix}/{export-node-name}_{datetime_of_prune_op}.jsonl`. Empty node name means pruning is disabled |
| `message-retention-days` | 0 | Number of days to retain messages after they are successfully delivered. Messages are pruned after this period. A value of 0 means pruning is disabled. |
| `remote-export-destination` | _(empty)_ | Specifies the remote storage service to use. Supported values are `s3` and `gcs`.  Leave empty if exporting to the local filesystem only. |
| `remote-export-url` | _(empty)_ | The connection string or URL for the remote storage location (e.g., a cloud storage bucket).  Used when exporting to a remote location. |
| `export-path` | _(empty)_ | The local filesystem path where archived messages are written. Used when exporting locally. |
| `remote-file-prefix` | _(empty)_ | An optional prefix added to the archived filenames in remote storage. |
| `max-archive-file-size-in-mb` | 100 | The maximum size of a single archive file in megabytes.  When this size is reached, a new archive file is created. |

## Section - Gateway Authentication: `[gateway-auth]`

This section configures optional HMAC-SHA256 gateway authentication. When enabled, all non-exempt requests must include a valid `X-Broker-Signature` header. This is useful when deploying the broker as a public-facing event ingestion gateway.

| Name | Default Value | Description |
|---|---|---|
| `mode` | `none` | Authentication mode. `none` disables gateway auth (current behavior). `hmac` enables HMAC-SHA256 signature verification on all non-exempt requests. |
| `hmac-shared-secret` | _(empty)_ | Base64-encoded shared secret for HMAC signing. Required when `mode=hmac`. Generate with `openssl rand -base64 32`. |
| `hmac-timestamp-tolerance-seconds` | `300` | Maximum age (in seconds) of a signed request before rejection. Protects against replay attacks. |
| `auth-exempt-paths` | `/_status,/metrics,/debug/pprof/` | Comma-separated list of URL path prefixes that bypass gateway authentication. Requests to these paths do not require a signature. |

### Signature Format

The `X-Broker-Signature` header value has the format:

```
t={unix_timestamp},v1={hex_encoded_hmac_sha256}
```

The signing payload is `{timestamp}.{raw_request_body}`. For requests without a body (e.g., GET), the payload is `{timestamp}.`.

The signature is computed as `HMAC-SHA256(signing_payload, base64_decode(shared_secret))`.

### Example (curl)

```bash
SECRET="dGVzdC1zZWNyZXQtZm9yLWhtYWM="   # base64("test-secret-for-hmac")
BODY='{"event": "order.created", "data": {"id": "123"}}'
TIMESTAMP=$(date +%s)
HEX_KEY=$(echo -n "$SECRET" | base64 -d | xxd -p -c 256)
SIGNATURE=$(echo -n "${TIMESTAMP}.${BODY}" | openssl dgst -sha256 -mac hmac -macopt hexkey:"$HEX_KEY" | sed 's/.*= //')

curl -X POST http://localhost:8080/channel/my-channel/broadcast \
  -H "Content-Type: application/json" \
  -H "X-Broker-Channel-Token: my-channel-token" \
  -H "X-Broker-Producer-Token: my-producer-token" \
  -H "X-Broker-Producer-ID: my-producer" \
  -H "X-Broker-Signature: t=${TIMESTAMP},v1=${SIGNATURE}" \
  --data "$BODY"
```

## Section - Dispatch Pause: `[dispatch-pause]`

This section configures pausing delivery per consumer or for the whole broker while broadcasts are still accepted. Jobs of paused consumers are parked; once a consumer is resumed a single drainer (one node at a time) moves its parked jobs back in pages and hands them to the cluster through `[broker] retrigger-base-endpoint`. See the [dispatch pause tech spec](./tech-specs/dispatch-pause-spec.md) and the [runbook](./runbooks/dispatch-pause.md).

| Name | Default Value | Description |
|---|---|---|
| `admin-token` | _(empty)_ | Shared secret (`X-Broker-Admin-Token`). It is required by the global pause endpoints and the internal hand-off endpoint, which are disabled while it is empty (global endpoints return 404 and drained jobs are enqueued on the draining node). With `admin-token-required-for-management` it also guards broker management. Never logged. |
| `admin-token-required-for-management` | `false` | `true` requires `admin-token` to create, update or delete channels, producers and consumers, and for consumer purge, DLQ purge and dead-job delete (401 without it); `GET` responses and `/_status` then omit channel, producer and consumer tokens unless the request carries it. Needs `admin-token` (startup error otherwise). While `false` those endpoints stay open as before and the broker logs a warning at startup. It is separate from `admin-token` so that setting the token for dispatch pause does not lock out management clients; before turning it on, make every management client (e.g. configuration management) send `X-Broker-Admin-Token`. |
| `registry-refresh-interval-seconds` | `5` | How often each node refreshes its in-memory pause snapshot (1–300). Hand-outs are always checked in the database, so a pause takes effect immediately; this only bounds wasted work on stale nodes. |
| `drain-interval-seconds` | `1` | Interval between drainer runs (1–60). |
| `drain-page-size` | `50` | Maximum parked jobs moved back per drain page, in one transaction (1–500). |
| `handoff-mode` | `http` | `http` hands drained jobs to the cluster through the load-balanced `retrigger-base-endpoint`; `local` enqueues them on the draining node. `http` requires `admin-token`. |
| `handoff-lease-seconds` | `60` | How long handed-off jobs are hidden from the retry worker; if a hand-off is lost the retry worker delivers them after this lease. Never less than 5 × `rational-delay-in-seconds`. |
| `handoff-timeout-seconds` | `5` | Timeout of a hand-off request (1–60). |
| `handoff-max-attempts` | `3` | Attempts per hand-off batch; each retry goes back through the load balancer (1–10). |
| `handoff-concurrency` | `4` | Concurrent hand-off requests from the drainer (1–64). |
| `handoff-high-water-mark` | `0` | Local queue depth above which a node answers hand-offs with 503 so the load balancer tries another node. `0` means `max-message-queue-size / 2`. |
| `handoff-local-fallback` | `true` | Enqueue a batch on the draining node once every hand-off attempt failed. When `false` the retry worker delivers the batch after the lease. |

Invalid values fall back to the default and a warning naming the key is logged.

## Sections  for Seed Dataset

For seed data of the application there are 5 fixed sections and a dynamic section per consumer configured. When Webhook Broker is used for System to System communication or ESB, channels would be relatively be within fixed channels. The sections are:

| Section Name | Description | Key | Value |
| -- | -- | -- | -- |
| initial-channels | Configure channels | Channel ID | Channel Name |
| initial-producers | Configure producers | Producer ID | Producer Name |
| initial-consumers | Configure a consumer | Consumer ID | Callback URL |
| initial-channel-tokens | Configure a channel token | Channel ID, must be present in `initial-channels`; if there is a Channel ID in `initial-channels` but not here, then it will get a random token | Token for the channel |
| initial-producer-tokens | Configure a producer token | Producer ID, same behavior as Channel ID above | Token for the producer |
| `Consumer ID` | Additional details about the consumer | `token` | Token for the Consumer specified by Consumer ID |
| `Consumer ID` | Additional details about the consumer | `channel` | Channel ID that this consumer belongs to; currently a consumer can be linked to a single channel only |

These changes are tracked and will get synchronized only during sync; that is if any change is made after initialization; it wont be reset to configuration on restart; but will be reset if this configuration changes anyway; for example, change in name will reset token to whatever it is in the config for a producer or channel.
