# stash distributed workers

## Architecture

Stash HTTP API and stash-bot keep their existing contracts. Vision descriptions
and Ollama text embeddings now use Stash's PostgreSQL-backed queue. The item
remains the durable source for submission/recovery: backfill retries missing
results after process restarts. Requests are keyed by model/input; vision also
includes the persisted item generation. Results remain available across RPC
cancellation and are applied only to the current item generation. Manual
Describe persists the pending intent before starting background preparation.
Stale results cannot overwrite newer uploads or descriptions.

The `/items` and `/similar` JSON lists use gzip when the client advertises it
with `Accept-Encoding`. This reduces transfer time for large storage lists over
the tailnet relay; stash-bot's Go HTTP transport negotiates and decodes it
automatically. Clients without gzip support keep the same uncompressed JSON.
Stored files and metadata are unchanged.

CLIP image embeddings and text-to-image search use the separate clip-embedder
queue. Its protobuf snapshot is committed under proto/embed; source is the
clip-embedder repository's proto/embed.proto from the coordinated worker rollout.
Ordinary builds generate the snapshot without reading a sibling checkout.

Workers call a local Ollama via HTTP because it is Ollama's supported inference
API; queue transport is gRPC. Models must match the coordinator: qwen2.5vl:3b
and bge-m3:567m (1024 dimensions). The initial Mac/WSL deployment uses CPU Ollama
in containers, with one concurrent inference and one loaded model. Mac Docker
cannot use Metal. No native background process is required.

PostgreSQL migration 008 is additive; startup preserves the established migration
behavior, now with one transaction and advisory lock covering ledger updates.
Existing descriptions/vectors are preserved. Source edits invalidate derived
vectors; no bulk reindex is started. Back up the stash PostgreSQL database before
rollout; the existing database backup must include the new queue tables.

## Worker lifecycle and security

Workers poll outbound gRPC/TLS via Caddy every five seconds. Readiness is reported
every 20 seconds, expires after 90 seconds, and is scoped to a token's worker ID.
Claimed tasks use random lease IDs, renew every 20 seconds, and become claimable
again after expiry. Completion validates owner/instance/lease and rejects stale
results. Failed attempts back off, with at most five attempts. Queued jobs have
no TTL; terminal results are retained for 30 days since last access.

Inference runs only on remote workers. The server Compose stack contains no
fallback worker; when every remote worker is offline, queued jobs wait. Models must be present before a worker reports ready.
The server stores SHA-256 token hashes in a protected credential registry;
workers mount their own raw tokens as read-only secrets. Never commit real .env,
tokens or registry files. WORKER_UID/WORKER_GID must match the owner of token
files so non-root workers can read mode-600 secrets.

Only WorkerService is public through Caddy. Consumer APIs/database/cache ports
are private. The shared workers hostname routes distinct protobuf services;
no SSH tunnels or public inbound ports on Mac/WSL are needed.

## Telegram history and durable delivery

Deploy the coordinator before the inbox-enabled stash-bot. The internal
`POST /telegram/items` accepts the same multipart fields as `POST /items`,
plus `telegram_chat_id`, `telegram_message_id`, `telegram_sent_at` (RFC 3339
with offset), optional `telegram_media_group_id`, and `telegram_file_id`.
Live uploads require `file_unique_id`. Use `media_type=animation` for Telegram
animations carried as MP4. Keep both routes restricted to trusted callers.
Desktop imports use `telegram_origin=desktop_export` and a required SHA-256
instead of a Bot API file ID. For locally assembled single-chat JSON from
Telegram Web, use `--web` on both plan and apply. Match the send time tooltip
with seconds and the local timezone. Never use the original forwarded post
date, a thumbnail, or an inferred caption. Web and Desktop share the owner's
message namespace while retaining the first receipt's provenance. Do not retry on the legacy replacement route.

Migration 015 is additive. The new route returns the ordinary Item with HTTP
201, including on replay. A new item has an optional RFC 3339 `sent_at` from
the source message. The stable item ID, `created_at` (addition time), existing
ordering and paging contract remain unchanged. The Notes client can show
`sent_at` when present. Earlier items have no verified submission timestamp.
Existing items are never relabelled, redated or reindexed by replay.
The receipt stores caption, album ID when available, digest, immutable object
key, provenance, message time and, for imports, a separate `recovered_at`.
Distinct messages can point to the same bytes. Desktop keys refer to the
bot peer as seen by the owner. Bot API keys refer to the chat as seen by
the bot. Never subtract offsets or assume their message numbers coincide.
A conflict with a recorded message or deleted target returns 409. Investigate
before any further action. Only a fresh item enters normal processing.
Concurrent unused upload reservations expire through the normal GC.

### Private reconciliation procedure

1. Use Telegram Desktop's **Export chat history** for just the bot dialog.
   Choose JSON, the whole period, photos, videos, GIFs and files at maximum
   size. Keep the directory and all plans private, outside Git. Verify the
   bot's numeric ID and owner ID against the configured bot and ROOT_ID.
   Include neither the bot token nor Telegram login credentials in commands.
2. Use a private loopback SSH tunnel to the verified coordinator. The Python
   3.9+ helper talks only to 127.0.0.1 and does not follow redirects. With a
   stable inventory, run the following using local values.

   ```sh
   umask 077
   python3 scripts/recover_telegram.py "$EXPORT/result.json" --bot "$BOT_ID" \
     --owner "$OWNER_ID" --port "$LOCAL_PORT" --plan "$PRIVATE/review.json"
   ```

   The default is read-only. The helper validates the peer before opening
   media, ignores other senders and unsupported kinds, uses date_unixtime
   in UTC, and keeps file_name or the exported basename. Telegram may omit
   original names, group IDs and file identifiers. The helper cannot recover
   those fields or enumerate messages already removed from the export.
   Months use UTC. Repeat counts overlap the status counts. Group coverage
   counts only explicit groups with both stored and unmatched members.
   For efficiency only same-size objects are streamed for hashing after a
   separate server integrity check. Any unreadable candidate object, short
   read or changing page inventory aborts the pass. Check SQL vs object keys,
   lengths, GC, multipart uploads and indexing failures separately first.
3. Examine missing candidates privately against known upload failures,
   search-by-image requests, intentional deletions, edits, conversions and
   ambiguous matches. Never infer loss from message number gaps, a filename
   or timestamp alone. Keep only confirmed send events in a separate mode
   0600 JSON array copied from the plan. Review the earliest occurrence
   first. Keep distinct repeated sends in the original plan for later batches.
   The proof binds each entry to its caption, IDs, original time and bytes.
4. Coordinate a single deployment window with Notes and pause other writers.
   Before rollout take a private PostgreSQL custom dump including receipts,
   a consistent MinIO snapshot and an offline inbox volume backup. Record
   the current image digests, verify the dump in a disposable database and
   compare counts and object checksums. Stop if backups cannot be verified.
5. Start with one verified photo and one video. Run the same command with
   `--apply "$PRIVATE/batch.json"` in place of `--plan`. Each batch accepts
   1–10 reviewed events. Each response is checked by downloading through
   the normal file endpoint and comparing SHA-256. After a timeout, rerun
   the same approved batch to resolve uncertain commits. Verify the receipts,
   captions, times, album membership, search, index jobs, and actual playback
   from the bot before continuing. Repeat the dry run after the last batch.
6. To roll back, stop the importer and inbox consumer, preserve the inbox
   and revert the images in reverse order. The extra columns and table can
   remain. Isolate any incorrect additions via the exact reviewed receipt
   keys and created_item flag. Check later references and user edits. Never
   delete shared items or restore over live data without explicit approval.
   Rehearse any data repair against restored copies first.

`make upload-test` tests concurrent deliveries, deletion, CLI dry run, replay,
partial albums, caption search and preservation on disposable PostgreSQL.
When ffmpeg is installed the CLI fixture generates and decodes real JPEG
and MP4 over the HTTP file endpoint. No Telegram account is required.

## Running

Workers, Ollama and their updater use `restart: always` so existing containers
start when Docker (including Colima) starts, even after a manual stop.
`make down` removes the containers and disables this automatic startup until
`make up`.

Copy the matching .env.server.example, .env.mac.example or .env.wsl.example to
.env and fill machine paths/endpoint. The same make up/down/logs/restart/ps
commands select the server or worker Compose stack. .env sets models, IDs,
profiles, resource limits, tokens and autodeploy. make config-check validates it.

For CPU Ollama, first start the stack with make up, then prepare its named model
volume using make models. Until both models are present, the worker is not ready
and the permanent server fallback continues accepting tasks. Model downloads
run only through this explicit command, never during checks or hooks.

## CI and autodeploy

For a coordinator-only deployment, include `[server-only]` in the head commit
message pushed to main. CI still checks and publishes the shared images and
deploys the coordinator by digest. It skips promotion of the stable worker
release, so automatic updaters keep their existing target. Use this only
when the deployed workers remain compatible with the new coordinator.

CI uses Make to check, build and publish immutable CPU (amd64/arm64)
images to public GHCR packages. Only after the server deployment succeeds is the
stable release marker promoted. The server consumes the already published amd64
CPU artifact by immutable digest with `make deploy-image`; it does not rebuild
application code. `make server-image` resolves that artifact for the exact SHA. WORKER_AUTODEPLOY=1 enables the container updater:
it downloads the approved digest, drains a busy worker, starts the replacement,
waits for Docker health, and rolls back on startup failure. Offline devices catch
up after returning. Machine .env and token mounts are preserved. The updater has
Docker socket access and manages only explicitly labelled workers in its own
Compose project. Its bootstrap source is vendored from transcriber's approved
updater at cd4dcb2393fdc159f76cb98570f99b724edc2384, adapted for these images.

The Russia-to-WSL deploy SSH hop selects `curve25519-sha256` and bounds connection
setup to 30 seconds. On 27 October the default hybrid key exchange stalled on
this tailnet path, while Curve25519 completed successfully. The restricted
receiver key and immutable image deployment remain in use.

make install installs pinned tools/dependencies; make format applies formatting;
make check is read-only analysis and existing Go tests. Models, inference, production queues and Telegram
are not used by ordinary checks. make versions shows tool/image pins. Version
sources are makefiles/versions.mk, go.mod or pyproject.toml/uv.lock. Standalone worker
health reflects readiness reports; docker logs includes structured lifecycle,
attempt outcome and duration without media, descriptions or bearer credentials.

## Monitoring

The private Prometheus endpoint binds only its prometheus-net alias, with no
published host port or Caddy route. Scrape failures return HTTP 503; stale values
are never emitted as a successful scrape. The coordinator snapshots queue state
and the latest compatible readiness reports, with explicit zero series for all
credential-registry worker IDs. Metrics contain no media, text, task IDs, token
values or instance UUID labels. Readiness has the same 90-second TTL as claiming.

Completion, failure, retry and lease-expiration counters are stored transactionally
with queue state and survive process restarts and terminal-job cleanup. Their
history starts at this rollout; old results are not retroactively counted.
P50/P95 duration gauges use successful jobs completed in the last 24 hours,
measured from coordinator lease acquisition and enqueue time respectively.
They include transport/model-loading time and are not device benchmarks.
Legacy results without recorded timestamps do not contribute to durations.

Startup runs the additive monitoring migration under the existing database lock;
source items and queue payload/results are preserved. This is an explicit
continuation of this project's startup-migration policy. Backups must include
queue metadata and counters as well as stored results.

`make monitoring-install` installs only this project's files into
MONITORING_DATA_DIR (default ~/.monitoring). Server `make up` calls it automatically;
worker stacks never change shared monitoring files. The existing Prometheus
file discovery and Grafana file provisioning pick up changes without restarts.

`make dashboards` renders the shared Stash/CLIP dashboard from
scripts/render_dashboards.py; `make monitoring-check` checks generated JSON and
all panel PromQL expressions with pinned promtool. Grafana URL: /d/compute-workers.
The dashboard's editable source belongs to Stash; CLIP owns its metrics contract
and scrape target. CPU/GPU devices need no inbound monitoring ports.

## Media preparation and embedding recovery

Backfill selects missing image vectors, and missing text vectors only when the
item has nonempty source text. Each embedding branch checks its stored vector
before loading media or submitting inference. Metadata/description changes still
invalidate text vectors through the existing generation trigger. Completed image
vectors are retained until the source media changes.

The server queues object references for vision and video/GIF frame preparation.
Workers download inputs over lease-authenticated `DownloadMedia` gRPC/TLS;
only the object referenced by an active lease is accessible. Workers receive no
MinIO credentials, signed URLs or arbitrary object-read API. Downloads are streamed
in 64 KiB chunks to temporary worker files, limited to 512 MiB and ten minutes.
Lease checks recur during download; normal heartbeats continue during preparation.
FFmpeg runs on the claiming worker, using the existing frame sampling and JPEG
encoding, with a single decoder thread. Prepared frames are limited to 16 MiB in
total, matching the existing task input bound. For CLIP the worker returns frames
to Stash, which submits the middle frame to the separate CLIP inference queue.
Queued object references and prepared results survive coordinator restarts.

Migration 010 adds a media capability flag, default false for existing reports.
The new coordinator accepts claims only from compatible media-capable instances;
old workers wait without consuming unsupported jobs. CI publishes the images,
deploys the coordinator, then promotes the approved release. Mac/WSL updaters
replace workers automatically; the updated server fallback covers their absence.
Existing queued text/frame-based vision tasks remain supported. Roll back code
without dropping the additive column; restore the previous approved worker image
if rolling back both sides.

`WORKER_MEMORY_LIMIT` (default 512m) and `WORKER_CPU_LIMIT` (default 0.5 CPUs)
control the worker process plus FFmpeg, independently of Ollama. Mac/WSL examples
use two CPUs; existing .env files retain the default until explicitly tuned.

`make proto-check` builds, formats without writes, lints and checks FILE-level
protobuf compatibility against `PROTO_BREAKING_BASE` (default HEAD^). CI supplies
the PR base or previous push SHA and fetches history; a missing base is an error.
Generated Go files remain ignored and are regenerated from committed protos.

## Repository layout and local operation

The root contains one Makefile. Version pins live in `makefiles/versions.mk`.
Compose configurations live in `compose/`:

- `server.yml`: coordinator and persistent storage, without an inference worker.
- `workers.yml`: device workers and their model cache/runtime.
- `workers.autodeploy.yml`: optional approved-release updater.

Use Make commands from the checkout root; Compose uses an explicit project
directory so relative paths, project names and named volumes survive this move.
Copy the appropriate machine example to `.env`; keep existing secrets and volumes
when updating an existing machine. `make config-check-examples` validates all
examples without reading production secrets. `make config-check` validates the
selected role, profiles, TLS transport, worker identities and secret mounts.
Remote workers use TLS and individual credentials. The server fallback's
plaintext transport is restricted to its private Compose service endpoint.

`make run` starts the coordinator in the foreground using exported configuration;
Ctrl-C stops it. The coordinator requires the database/storage configuration and
credential registry described in the server example. Prefer `make up` to run the
complete stack; `make down` stops it without deleting named volumes. Model downloads
and inference are excluded from ordinary checks.

Committed protobuf snapshots are regenerated with `make generate`; ordinary
builds never synchronize from a neighboring checkout. Refresh a consumer snapshot
explicitly from its canonical repository and review compatibility before delivery.

Successful CI deployment records its immutable image in ignored
`.server-release.env`; subsequent Make commands retain it. The previous value is
kept in `.server-release.previous.env`. For a manual rollback, first select the
compatible Git revision, then pass its saved digest as `SERVER_IMAGE` to
`make deploy-image`; database migrations/data are not rolled back automatically.
Keep the pre-migration container images until the first successful rollout.

CI actions use the Node.js 24 runtime. This concerns the actions themselves,
not the application's Go/Python runtime. GitHub-hosted runners supply it;
self-hosted runners must meet the selected actions' minimum runner version.

## Container names

Compose uses explicit service names without replica numbers. Set
`CONTAINER_NAME_PREFIX` (for example `dev-`) for an additional local or CI stack
on the same Docker host. Keep Compose project/service labels and volume names
unchanged; clients address services or explicit network aliases.

## Migration from server

See [MIGRATION.md](MIGRATION.md) for the placement, data verification and rollback.

The WSL coordinator uses a separate stash-coordinator checkout and a dedicated
Tailscale sidecar. CI reaches native WSL SSH through a key restricted to the
deployment receiver on Russia; Git fetch uses the public HTTPS origin.

Migration 011 rebuilds the inconsistent legacy `file_unique_id` index without
deleting items/files or changing their original metadata, timestamps or vectors.
For each duplicated Telegram ID, the newest-created item (then greatest item ID
on a tie) owns re-upload deduplication. Older copies retain their `file_unique_id`
and are marked `file_unique_id_legacy_duplicate` in PostgreSQL; they remain
available through ordinary item listing, search, download, edit and deletion.
The unique index covers only deduplication owners, including all new items.
Re-sending updates the owner; deleting it does not promote a historical copy:
the next upload creates a new owner. The marker is operational database metadata
and does not change the existing JSON API. A fresh database backup is required
before rollout; startup applies this migration atomically under the existing lock.
An older binary must not be deployed after 011 because its unfiltered lookup could
choose a historical copy. Restore a compatible binary or forward-fix it.

`make migration-test` (also part of `make check`) runs synthetic duplicate/null
fixtures, the embedded repository lookup, btree heap coverage and a complete
logical dump/restore in a temporary pinned PostgreSQL container. It needs Docker,
publishes no ports, mounts no host data and never reads application DB settings.

## Safe file replacement and cleanup

Every upload reserves a fresh `uploads/<UUID>` object key in PostgreSQL before
writing to MinIO. Filenames remain item metadata; existing legacy paths remain
readable. Re-upload commits the new reference, processing generation and cleanup
of the previous key atomically. Concurrent uploads of the same Telegram identity
serialize only their database publication, including the first upload. The last
successful publication wins while preserving the item ID and creation time.

Migrations 012/013 add `file_gc`, separate upload expiry and indexes; they do not
rewrite items or objects. Upload expiry never changes when cleanup is retried.
Startup applies it under the existing migration lock. Include the journal in
database backups. Uploads are bounded to 30 minutes; their reservations last one
hour. An expired reservation cannot publish a file. Failed/cancelled uploads and
lost commit responses never trigger immediate object deletion: committed item
references determine which objects remain live.

The coordinator resumes GC on startup and every minute, at most 100 objects per
pass with a 15-second timeout per object. Replaced/deleted objects have a one-hour
grace period. Item deletion atomically journals cleanup and returns before MinIO
removal. GC excludes every key still referenced by an item, locks each journal
entry through removal and retries failures after one minute. Deleting an already
removed object is safe. Legacy unreferenced objects created before this journal
are not automatically discovered or deleted. Incomplete MinIO multipart uploads
remain subject to the storage administrator's existing lifecycle policy.

Use a fresh database backup before rollout. Keep the additive migration on
rollback; stop the new GC before running an older coordinator. Older upload code
does not maintain this journal and reintroduces unsafe replacement, so prefer a
forward fix. Objects already collected cannot be restored by rolling back code.

`make upload-test` (included in `make check`) runs upload/GC tests with the Go race
detector and the pinned PostgreSQL image. It creates disposable databases and a
random loopback-only port, mounts no host data and never reads application DB
configuration. Synthetic object storage models partial writes and lost responses;
the suite does not upload to production MinIO. It covers SQL rollback, cancellation,
uncertain commit, concurrent first/re-uploads, expired reservations, GC retries,
restart recovery and concurrent collectors protecting live references.

## Durable transcription recovery

Migration 014 adds `transcription_tasks` and a separate item
`transcript_generation`. Before Submit, Stash commits a unique
`stash:transcript:<UUID>` request ID for the item/generation and immutable media
key. Retries, including after a lost response or restart, reuse the same request
ID, format and bytes and set `retain_until_ack=true`. Existing job IDs are adopted
without submitting a duplicate. A missing legacy result clears the expected job
ID and resubmits through the durable request instead of becoming stuck forever.

Terminal text/error and the guarded item update commit before Ack. A retryable
Ack intent survives restarts and uncertain commits. `NOT_FOUND` during Ack is
accepted only after durable terminal receipt; before receipt it causes recovery.
Remote error text is neither logged nor exposed. Permanent failures retain the
existing empty-transcript marker. Completed journal rows retain identity/outcome
metadata, with their duplicated result text cleared after acknowledgement.

Re-upload and manual transcript edits advance `transcript_generation`;
description/AI/embedding changes do not. Applying a result checks generation,
media path and expected job ID. Late results for replaced, edited or deleted
items are durably recorded and acknowledged without changing current content.
Outstanding submissions keep their immutable source objects out of file GC,
including after logical item deletion, until terminal receipt resolves possible
lost Submit responses. An upstream outage can therefore retain obsolete source
files; this is deliberate recovery state, not an orphan sweep.

Startup resumes journal submission, polling and Ack. Transient failures use
persisted backoff from five seconds to five minutes; the submission recovery pass
runs every minute. Ordinary status polling runs every five seconds. Work per pass
is bounded to two uploads and 32 statuses/Acks. Include the journal in database
backups and make a fresh backup before rollout. Keep migration 014 on rollback;
an older coordinator cannot provide these recovery guarantees. This release
requires the existing Transcriber Ack/retention API before activating Stash.

The consumer proto subset under `proto/whisper/whisper.proto` preserves its
existing Go package and wire fields. Ack and fields 4/5 of `TranscribeChunk` are
copied from canonical Transcriber `proto/whisper.proto` at
`6b785fb9f1aed42c31e76a955713a5fa370aea4b`. Worker-only services are intentionally
excluded. Refresh this subset explicitly from a reviewed canonical revision;
ordinary builds use only this repository and `make proto-check` verifies FILE
compatibility with the previous revision.

`make upload-test` also runs the PostgreSQL transcription recovery suite with the
race detector and synthetic remote results. Ordinary `make test` includes an
in-memory gRPC test of retained Submit/replay/Ack, including an early replay
response. No production media, transcription or inference is used in these tests.

## Search and browsing

`GET /items` remains a JSON array for existing consumers. `GET /items/page`
returns `{"items": [...], "total": N}` with `limit` (1–100, default 10) and
`offset` (0–1000000). It applies `q`, comma-separated `tags` and `exclude_tags`
before pagination. Ordering includes the item ID to stabilize equal timestamps.
Concurrent uploads/deletions can shift offset pages; refresh restarts browsing.
The count and page are separate reads and can briefly differ during writes.

Text search combines literal phrase matching at word boundaries with Russian and English full-text
matching, including word forms and changed word order, across filenames,
descriptions, captions, transcripts and tags. Matches rank by relevance, then date.
Tags compare without case sensitivity; every positive tag is required and any
negative tag excludes the item. `%` and `_` in a query are literal characters.
This API needs HTTP for the independently deployed Telegram client's existing
contract; the existing list response is preserved during rollout.

Similarity excludes files with no usable query-space vectors and nonpositive
scores. Missing branches do not push an item ahead of scored matches. Available
text/image scores use their weighted average, then deterministic date/ID ordering.
Query embedding branches run independently with a 20-second budget each: one
provider failure retains the other provider's results. No providers returns HTTP
503; a selected file without a visual index returns HTTP 409. Image search needs
CLIP; model/checkpoint spaces and existing vectors are unchanged.

`make upload-test` also exercises real PostgreSQL/pgvector search, partial and
missing vectors, language matching, tag filters and pages beyond 1000 items using
synthetic data in a disposable database. No production data or models are used.

### Updating tags from Notes

The internal HTTP API exposes the same `items.tags` array used by uploads,
search and the timeline. No migration or external processing is required.
Keep these routes behind the same private boundary as other item mutations.

* `GET /items/tags?q=prefix` returns `{"tags":["Summer trip"]}` with at most
  50 suggestions, most frequently tagged items first. Omit `q`, pass an
  empty value or pass a single `#` for popular tags. Prefixes are literal.
* `POST /items/tags/update` takes `items`, `add` and `remove`. Supply 1–128
  distinct items with a lowercase UUID `id` and the exact RFC3339Nano
  `updated_at` returned by Stash. Both tag arrays are required. Each accepts
  0–50 strings and at least one array must be nonempty.
* Each response item contains only `id`, `updated_at` and the current `tags`.
  The `items` array follows request order. Keep the returned timestamps for
  the next edit, including all fractional digits.

A new tag contains 1–48 Unicode characters after NFC normalization, removal
of one optional leading `#` and collapsing spaces. Commas separate tags in
existing filters and cannot appear inside a new tag. Control characters,
duplicates and overlap between the two arrays return HTTP 400. Matching is
case-insensitive. Other tags retain their original spelling and order,
including legacy strings outside these limits. Invalid historical labels
are excluded from suggestions and preserved during edits.

For a user query such as `#Summer trip`, send
`GET /items/page?tags=Summer%20trip`. The entire phrase is one exact tag.
A URL-encoded leading `%23` in the tag filter is also accepted. Use `q`
for general text search. Positive and negative exact filters use the same
tag normalization on list, page and similarity requests.

Stash locks selected rows in ID order and checks all versions before writing.
A missing item, a future version or an outdated selection requiring any
write returns HTTP 409 for the whole batch. If a reply was lost, retry the
same body. Older versions are accepted only when every requested change is
already present. The server then returns current tags and timestamps without
another write. On conflict, refresh the selection before editing again.

## Настройки наблюдаемости

`monitoring/observability.json` описывает только компоненты и ресурсы этого
проекта: правила разбора логов, targets метрик и дашборды. Стандартные JSON/logfmt
логи и метрики контейнеров собираются общими средствами; пустой список ресурсов
не отключает общий сбор.

`make observability-check` проверяет пакет без сети, Docker и соседних checkout
(Python 3.9+). `make observability-export` создаёт `.observability/package.tar`;
CI публикует его как artifact. Экспорт содержит явно перечисленные файлы,
ревизию и SHA-256. Незакоммиченные ресурсы помечаются `source_state=worktree`.
Приватные `.env`, credentials и карта инфраструктуры в экспорт не входят.

В ресурсах задаётся логическое размещение `local` (сбор метрик рядом с сервисом)
или `central` (центральные провайдеры). Физическое размещение и набор других
пакетов задаются закрытой конфигурацией доставки. Сборщик строит итоговый файл
из закреплённых экспортов; обычная сборка этого проекта не зависит от них.
Копия Python-инструмента закреплена SHA-256 в `monitoring/tool.lock.json`.

### Native model log levels

The service-owned log policy classifies recognized llama-server loading and
inference progress as debug. Explicit allocation failures and failed HTTP
requests remain errors; compatibility warnings remain warnings. Unrecognized
native output remains visible as unknown for further investigation.

Dashboard-only updates use `[resources-only]` in the main commit message. CI
checks the package, while worker publication and application rollout are skipped.
The pinned observability package is delivered through the collector CI/CD.

## Private media browsing in Notes

Notes uses the existing internal HTTP service behind its authenticated mobile
API. No public Stash route, MinIO credential or model endpoint is required.
Search results from `/items/page`, `/items` and `/similar` include an optional
boolean `indexed`. It reports presence of the visual embedding used by
`/similar?item=...`. Text search and transcription are independent. This is
a read-only projection of existing rows and does not enqueue work.

- `GET /items/{id}/preview` returns a JPEG with a maximum edge of 480 pixels
  and a maximum size of 512 KiB. One ffmpeg decoder runs at a time with a
  five-second deadline and a ten-second total request budget including queue
  time. It reads a seekable sample of up to 4 MiB from the start and 1 MiB
  from the end of the object. The temporary file is unlinked before use.
  Only the input descriptor and selected media demuxers are allowed. Documents
  return 415. Unsupported codecs, oversized images, or files whose first frame
  or metadata falls outside the sample may return 422. Show a placeholder in
  that case. Do not fetch the original while rendering the list.
- `GET /items/{id}/file` still downloads the original for Telegram. MinIO
  supports HEAD and single byte ranges for video playback (206, or 416 for
  unsatisfiable ranges). Access logs and HTTP server traces record route
  templates without search queries and item identifiers.

Run `make check` with Docker, Buf and the Go plugins installed. Install ffmpeg
with the fd protocol on the development host to exercise real JPEG, GIF and MP4
preview decoding in `TestPreviewWithFFmpeg`. The test skips only if ffmpeg is
unavailable. The server image already includes ffmpeg.

### Chronological browsing

`GET /items/timeline?limit=24&cursor=<item UUID>` returns `items`, the total
number of distinct stored items in `total`, and `next_cursor`. Omit the
cursor for the first page. The default limit is 24 and the range is 1–100.
An empty next cursor marks the end. The next request resumes after that
item in the current order, so inserts ahead of it do not shift the page.
Each response uses one PostgreSQL snapshot. A malformed cursor returns 400.
If its item disappeared, 409 tells the caller to refresh. Refresh also picks
up new receipts that change the position of previously returned items.

Each item appears once with its earliest verified `sent_at` on the current
storage key. The query compares the item's timestamp with matching receipts
and ignores a timestamp inherited from an older object after replacement.
Indexing, recovery and insertion times never substitute for a send time.
Undated items follow dated items, newest creation first, then descending ID.

Albums share a nonempty media group within one chat and message namespace.
Web and Desktop exports use the sender's namespace, separate from Bot API.
Albums sort by their latest member's time (`album_at`), then descending maximum
message number and stable item ID. Members retain their own send times and
ascending message order, including across page boundaries. Use `album_at`
for day headers when an album spans midnight. The response includes visual
index readiness but omits file keys, Telegram identifiers and processing errors.
Search and similarity ranking are unchanged.

`make upload-test` uses synthetic receipts and 3,000 fixture items to check
chronology, cursor stability, replacements, repeated imports and album order.
