# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

Refity is a Docker private registry with SFTP backend storage. It stores image blobs and manifests on any SFTP server (e.g. Hetzner Storage Box) while exposing the standard Docker Registry HTTP API v2 for `docker push`/`docker pull`. It includes a web UI with JWT-authenticated REST API for managing repositories and groups.

## Build & Run Commands

### Full stack (Docker)
```sh
cp .env.example .env   # fill in SFTP credentials
docker-compose up -d   # backend :5000, frontend :8080
```

### Backend (Go)
```sh
cd backend
go build -o server ./cmd/server        # build
go run ./cmd/server                     # run (requires .env vars exported)
go test ./...                           # run all tests
go test ./internal/registry/...         # run tests for a single package
```
Requires CGO (sqlite3 driver): `CGO_ENABLED=1`. Alpine builds need `gcc musl-dev`.

### Frontend (React/Vite)
```sh
cd frontend
npm install
npm run dev        # dev server on :8080, proxies /api to localhost:5000
npm run build      # production build to dist/
```

## Architecture

### Two-router backend
The Go backend (`cmd/server/main.go`) runs a single HTTP server on port 5000 with two separate routers multiplexed by path prefix:

- **Registry router** (`internal/registry/`) — implements Docker Registry HTTP API v2 at `/v2/*`. HTTP basic auth against the users table; any account may pull, only `admin` may push or delete, and access tokens may do what their scope says (`basicAuth` in `router.go`; a GET on an upload URL counts as a write because `?digest=` commits it). Handles blob uploads (chunked/monolithic with resumable session tokens), manifest PUT/GET/DELETE, and tag listing.
- **API router** (`internal/api/`) — REST API at `/api/*` for the web UI. JWT-protected. Provides dashboard stats, repository/group CRUD, auth endpoints, and optional Hetzner FTP usage stats.

### Storage layer
Two storage drivers implement the same interface:
- **Local driver** (`internal/driver/local/`) — filesystem staging area (`/tmp/refity`). Used for blob upload assembly before SFTP transfer.
- **SFTP driver** (`internal/driver/sftp/`) — connection-pooled SSH/SFTP client. One 4-connection pool serves both the registry and the web API. Pipelined reads/writes, multi-connection parallel upload for large blobs, atomic temp+rename uploads, and a stall watchdog (`SFTP_STALL_TIMEOUT`) that kills connections that stop making progress.
- **Upload spool** (`internal/spool/`) — durable on-disk queue (`<data>/spool`, one `.data` + `.job` pair per pending upload). Background workers retry with exponential backoff until the upload succeeds; jobs resume after restart.
- **Read cache** (`internal/readcache/`) — LRU disk cache (`<data>/cache`) of digest-verified blobs and digest-addressed manifests; concurrent cold reads share one remote download.

Blob upload flow: client PATCHes chunks to local staging → on final PUT the staged file is hashed (streamed, never loaded into memory) and verified → async mode: moved into the spool and `201` returned immediately, workers upload it; sync mode (`SFTP_SYNC_UPLOAD=true`) or spool over `SPOOL_MAX_BYTES`: uploaded before responding → metadata recorded in SQLite.

Read flow (blob/manifest GET/HEAD): spool → read cache → SFTP. Remote blobs are streamed (headers first, `Range` supported) and resumed from the current offset if a connection stalls.

Why parallel connections: x/crypto/ssh uses a fixed 2 MiB channel window, so one SSH connection is capped near window/RTT (about 1 MB/s at 0.2–0.5 s RTT). Multiple connections are the only throughput lever.

Connection budget: Hetzner allows up to 10 simultaneous connections per Storage Box account. Refity uses 4 (one pool shared by registry and web API); keep other tools (backup jobs, manual `sftp` sessions) within the remaining 6. Uploads and downloads together hold at most pool size − 1 connections (one shared budget), so metadata calls (HEAD, Stat, folder creation) always find one free. Consequence: downloads can queue behind upload parts (and vice versa) while a large push is being uploaded; a queued download simply starts later.

Outages: the pool reconnects in the background forever (backoff 5s → 5min per slot); while no connection is available, registry calls fail after `SFTP_ACQUIRE_TIMEOUT` with 503 (Docker retries) instead of hanging. After 3 consecutive SSH authentication failures (or the very first one at startup, before any login worked) all dials pause for 5 minutes. When a pause ends exactly one probe login goes out; the other refills wait for it. A rejected probe doubles the pause up to a cap (5 → 10 → 15 → 15 min with the default 15 min cap; `PoolOptions.AuthPauseMax`); a successful one resumes normal reconnects. A caller that gives up while a connection's health check is still running never costs that connection; only a failed check discards it. Reason: this is generic resilience for a genuine auth failure or outage, not a description of an observed block. Hetzner Storage Boxes are reported by the community to throttle repeated failed password logins (fail2ban style; duration undocumented, not verified by us), so a burst of failed logins from every pool slot is avoided; starting without SFTP (instead of crash-looping under `restart: unless-stopped`) follows from the same rule.

Debugging logins by hand: `sftp -b` implies `BatchMode=yes`, which disables password authentication and fails with "Permission denied" even with correct credentials. Use `sftp -o BatchMode=no ...` to test a password login.

Restarts are survivable without SFTP: the process always starts, even when no login works (the pool starts empty and fills in the background; only bad configuration such as missing FTP settings or unusable directories is fatal). Behaviour while SFTP logins fail or the Storage Box is unreachable: pushes in async mode still succeed (spooled locally, uploaded once the remote is back); pulls of anything in the spool or read cache are served locally and tag lists show spooled tags; everything else (blobs/manifests only on the remote, tag lists with nothing spooled, synchronous uploads) answers 503 `UNAVAILABLE` after `SFTP_ACQUIRE_TIMEOUT`, which Docker treats as retryable. Watch the `spool` block in the dashboard API (`pending`, `oldest_age_seconds`, `last_error`) and the `WARN [SPOOL]` log line emitted every minute once the oldest pending upload is older than 10 minutes.

Startup log: the backend logs either `Server supports posix-rename@openssh.com: uploads replace files atomically` or `Server lacks posix-rename@openssh.com: uploads use remove+rename after the new temp file is verified (old version stays until then)`. In the second case a tag manifest is briefly absent between the remove and the rename (never partial).

Container shutdown: on SIGTERM the server drains HTTP requests for up to 30 s, then stops the upload workers (pending jobs stay on disk and resume on the next start). Docker's default grace period is 10 s, so `docker-compose.yml` sets `stop_grace_period: 45s` on the backend service; keep that in other deployments, otherwise in-flight pushes are killed mid-drain.

Sync mode caveat: with `SFTP_SYNC_UPLOAD=true` the request body is staged locally first and uploaded after the digest check (the old direct body-to-SFTP stream could not be retried on another connection). The final PUT therefore waits for the whole remote upload with no bytes flowing to the client, which can exceed an upstream proxy's response timeout (e.g. Cloudflare's 100 s) for large layers. Prefer the default async mode behind such proxies.

Healing corrupt blobs: before the spool, the sync streaming path wrote blobs straight to their final remote name and did not remove the file when digest verification failed afterwards, so blobs written that way can exist with the right size and wrong content. The "same size means already uploaded" shortcut would then trust that corrupt copy forever. Three things now deal with this:

- **On the upload path.** Size alone is not proof, so before skipping an upload because the remote already holds a file of that size, the blob is verified against the digest its path is named after (`remoteBlobIsCorrect`). Anything short of a confirmed match means write — including a blob too large to re-read here (`healVerifyMaxBytes`) and a remote that could not be read, since neither is evidence that what is stored is what the client just pushed. Without this a corrupt same-size copy survived every push, and the moment the heal or the audit removed it, the client was left holding a 201 for bytes that no longer existed anywhere. Verification answers in three states (`verifyResult`: matches / mismatch / unchecked), because "could not check" means different things to the two callers: the heal leaves it for the audit, the upload path writes it. The cost is a full download of the blob on a re-push, avoided entirely when a digest-verified copy is already in the read cache (`cachedBlobMatches`), which is the common case for the unchanged layers a rebuild re-sends. That short-circuit trusts the local copy and never looks at the remote, so damage that appears on the remote behind the cache's back is not noticed by this path until a read verifies it again and the heal or the audit removes it; the read path is the backstop for that, not the upload path. Only the read cache counts, not the spool: a spool job is an upload that has not happened yet, and treating it as proof would make every first push skip itself.
- **On the read path.** The read cache hashes every object it fills and reports a mismatch as `readcache.ErrCorrupt`. `serveBlob` reacts by deleting the remote file. Guards: only digest-named (immutable) paths are ever deleted; the digest argument must equal the path's base name (so a mis-wired call site fails closed instead of deleting a good file); and the bytes at the path are hashed again under the same per-path lock the writers hold across a whole upload, because a pull's fill keeps an open handle to the file it started reading and a concurrent push can leave it hashing bytes that are already unlinked. A file that has since become correct is left alone, and a failed re-check simply defers to a later pull. Re-verification is capped at `healVerifyMaxBytes` (64 MiB) and `healVerifyTimeout` (2 min); above the cap, or when the read cannot be completed, the heal leaves the blob alone rather than delete something it could not read — so large layers are the audit's job, and a storage blip never reads as corruption. The re-read uses `ReaderWithDeadline`, which puts a transport deadline on the connection and takes a slot from the shared long-operation budget, so a slow link ends the attempt and background verification cannot starve live traffic. The re-read uses `ReaderWithDeadline`, which puts a transport deadline on the connection for as long as the reader is open, so a slow or dead link ends the attempt instead of holding the lock — the stall watchdog is no longer the only backstop.
- **Removed paths are marked** (`corrupt` map in `storage.go`, persisted to `<spool>/corrupt-paths` so a restart cannot re-arm the size-trust bug). `markCorrupt` only accepts a digest-named path inside a `blobs/` directory (`isCorruptMarkable`) — `isDigestPath` matches on the base name alone and would also accept a `manifests/<digest>` copy, which no caller marks and which must never be able to pin an unrelated re-upload. A re-push of a marked digest is actually written even though its size matches the corrupt copy that was there, and the mark is cleared once that path is uploaded through the normal path (`retireLocal`, reached by every upload mode) — a blob restored by other means (a manual copy, say) keeps its mark until it is pushed once. Deleting a repository clears its marks, since the remote folder is going away and a surviving mark would follow the name into its next life. Note what the mark is for: it makes a re-push correct, it does not restore the blob by itself. After a heal removes a corrupt copy, a client that merely pulls gets a 404 and only a re-push (or a rebuild that pushes it) brings it back. So the damage is repaired but the image is not usable again until then, and the dashboard reports those outstanding marks in `corrupt` (`removed`, sorted `paths` capped at 50, `oldest_age_seconds`), with a periodic `WARN [CORRUPT]` log line.

`POST /api/maintenance/audit-blobs` (admin) walks every digest-named blob sitting directly in a repository's `blobs/` directory and removes mismatches. It is how damage is found for blobs nobody has pulled since, and for blobs over the read-path size cap. It never audits `manifests/`: a manifest stored in Docker v2 form is deliberately not byte-identical to the digest it is stored under (it is rewritten to OCI on read), so auditing one would delete valid data. A repository is recognised structurally — a `blobs` directory counts only when its parent also holds a `manifests` directory — because no depth or path-substring rule works: a repository is one or two segments below the root depending on whether it has a group, `CreateRepositoryFolder` accepts arbitrary names, and a group or repository literally named `blobs` is otherwise indistinguishable from the blobs directory itself. (An earlier substring rule let a repo-scoped `remove=true` run delete a sibling repository's manifest.) The walk consequently descends into names it has not recognised yet, so it does ask the server to list tag manifests and gets "not a directory" back; those are expected and are not counted in `failed` (only genuinely unreadable directories are). `?repository=group/repo` limits the walk to that repository; the name is validated with `validateRepoName`, because it becomes a path the walk deletes from and `..` would otherwise reach outside `registry/`, `?remove=true` performs the deletion (the default is report-only), and `?timeout=…` bounds the run (default 2 h; it stops cleanly and reports `timed_out`). Removal takes the same per-path lock and re-confirms the damage first, so a blob pushed while the audit is walking is never deleted — but blobs that appear after the directory listing are not scanned in that run, and each directory is listed once, so a path reachable more than one way is not counted twice. Hashing one blob is bounded by `auditHashTimeout` (5 min) with the same transport deadline as the heal, so a single slow blob cannot sit on a path lock for the whole run. Blobs over `auditMaxBytes` (1 GiB) are reported as `too_large` rather than streamed. Run it when the box is idle: it is not on any push or pull path.

Repository delete (`DELETE /api/repositories/{repo}`, `registry.DeleteRepository`) moves the DB rows into a trash item, purges the repo's cached objects and any corrupt marks (`registry.PurgeRepo`) and renames the remote folder to `registry/.trash/<id>-<time>`; if the rename fails, the rows come back and the answer is 503. `?permanent=true` (or a trash that is off) takes the same way and deletes the folder in the background. With uploads pending the answer is 409 unless it is permanent. Marks are dropped there because the remote folder is going away, so a mark has nothing left to guard against and would otherwise follow the repository name into its next life. Remote `*.uploading-*` temp files older than 24 h (crashed uploads) are swept at startup.

Group delete (`DELETE /api/groups/{group}`, admin) answers 409 while the group has repositories. The UI (`DeleteGroupDialog.jsx`) deletes them first, one request each, so no request has to outlast a proxy timeout. The final call removes the whole folder, including files an earlier repository delete left behind and images old versions accepted without a group (`own_tags` in `GET /api/groups/{group}/repositories`), then the rows. Storage goes first here: if it fails (503) the group stays listed and the delete can be repeated.

Tag and artifact delete (`internal/registry/delete.go`), modelled on Harbor:
- **Tag** (`DELETE /api/repositories/{repo}/tags/{tag}`, `DELETE /v2/<name>/manifests/<tag>`): removes the name only; the image stays pullable by digest.
- **Artifact** (`DELETE /api/repositories/{repo}/artifacts/{digest}`, `DELETE /v2/<name>/manifests/<digest>`): removes the manifest and every tag of the repository that points at it. Refused with 409 while a tagged multi-arch index in the repository references it. The manifests a deleted index consists of are recorded in `released_manifests` (retention does the same): the garbage collection then treats them as unused unless another manifest needs them, even without `untagged`. This matters for nearly every image: a current Docker pushes an index with an attestation. A push clears the record.
- Neither removes layers; the garbage collection does.
- Each file goes through `removeManifestFile`: under the uploaders' path lock, remote first, then the spool job, the read cache and the database row. If storage is unreachable the answer is 503 and nothing has changed. A push spooled while the delete runs wins and keeps its row.
- `deleteCount(repo)` moves on every delete. Anything that reads a manifest and stores something derived from it later (cache fill, OCI copy, database row) compares it, so a concurrent pull or push cannot bring a deleted manifest back.

Trash (`internal/registry/trash.go`, 7 days by default, 0 = off, set in the UI): deleting takes effect at once, and what was deleted can be restored.
- Tag and image: the manifest is kept in the `trash` table, and the garbage collection treats it as a root (`TrashedManifests`), so its layers stay. Restoring checks first that every part is still stored (`checkComplete`).
- Repository: folder and rows as described above. Its trashed tags and images become children (`parent_id`) and return with it.
- `.trash` and `.backup` below `registry/` cannot be group names; every walk over `registry/` must skip names that start with a dot.
- What a cleanup removes does not go to the trash. Order when deleting: trash item first, then the files.
- The time is part of the folder name because ids start again after an older database was restored.

Access tokens (`tokens.go`): `rft_` + random, only the SHA-256 is stored, used as docker password with any user name. Scope is push or pull plus repository patterns. A token never deletes and never opens `/api/` (the one of the vulnerability scanner opens `/api/scanner/`). A `/v2/` path can be read as more than one repository name, so `requestRepositories` returns every reading and the token needs access to all of them; a new `/v2/` route must be covered there. The actor (user, token or system) travels in the context (`auth.WithActor`).

History and webhooks (`events.go`, `webhooks.go`): `Record` writes a line to `activity` (kept 180 days) and queues the webhooks. The queue is in memory: a restart loses deliveries that were still being retried. A webhook URL is a credential, so the API returns only its host and errors never contain it. Private addresses are allowed (deploy hooks live there), link-local ones are not, and redirects are not followed. `setProblem` reports a lasting problem once when it starts and once when it ends.

Pulls (`pulls` table) are counted per manifest GET, not HEAD, by digest. `keep_pulled_days` in the tag rules keeps images pulled within that time.

Moving a tag (`PUT /api/repositories/{repo}/tags/{tag}` with `{"source": tag or digest}`, `TagImage`) goes through `storeManifest` like a push, so immutable tags and locks apply. `GET /api/repositories/{repo}/images/{ref}` (`image.go`) reads manifest and config; the comparison page builds on two of these answers.

Backups (`backup.go`): `VACUUM INTO`, gzip, upload to `registry/.backup/`, daily by default, 7 kept; a failed one is tried again after an hour. They contain password hashes, webhook URLs and the passwords for the second storage and Docker Hub, and are not encrypted. `./server backups` and `./server restore <name|latest>` (`cmd/server/restore.go`) work without a running registry, which has to be stopped; the old database file is kept beside the new one. Tags pushed after the backup are added with `sync-tags?apply=true`; tokens revoked and users deleted since then are back.

`jobs.go` runs these once a minute: backup due, trash due, history pruning, health.

Docker Hub cache (`internal/registry/mirror.go`, settings key `docker_hub`, off by default): one group (`hub`) whose repositories are fetched from Docker Hub on demand.
- `mirrorPath` rewrites `/v2/hub/grafana/grafana/…` to the repository `hub/grafana__grafana` (`library/` is dropped) before authorization. Use `isMirrored(repo)` wherever a repository is treated as the user's own: nobody pushes there or moves tags.
- Manifests are stored and served byte for byte; never rewrite them to OCI. A tag is compared with Docker Hub by HEAD (does not count as a pull) at most every 10 minutes; the stored copy is used when Docker Hub fails, limits or no longer has it.
- Docker asks for a `sha256-…` signature tag as well: answer 404, not 503, when Docker Hub is away, or pulls of stored images fail.
- A client that already has layers does not request them, so `completeMirrored` fetches the rest a minute later. The Docker Hub token is sent only to `*.docker.io`.
- `policyFor`: a cleanup deletes images nobody pulled for `unused_days`; `keep_last` does not apply.

Second copy (`internal/registry/copy.go`, settings key `second_copy`): once a day everything below `registry/` except `.trash` goes to a second SFTP server in the same layout, blobs first, then manifests, then tags, so that an interrupted copy never has a tag without its layers.
- Files named by digest are compared by size, tags by content. Layers are hashed on the way; damaged ones are left out.
- `registry/.refity-copy` marks the target. A target with other content, or the main storage itself, is refused. Deleted files stay `keep_days` (table `copy_missing`); an empty main storage never empties the copy.
- The host key is pinned at the first connection (`ErrHostKey`).

Vulnerability scan (`internal/registry/scan.go`, `internal/api/scan_handler.go`, folder `scanner/`): a container of its own polls `POST /api/scanner/next`, runs Trivy and posts the report. It keeps an SBOM per image, so an image is downloaded once and the daily check takes a moment.
- `/api/scanner/` accepts exactly one access token, the one in the scan settings (`ScannerRequest`). `isScanner(ctx)` marks its pulls: they are not counted and do not refresh the Docker Hub cache.
- A result is accepted only for an image that was given out (`scanJobs`). Leases are in memory; after a restart the image is given out again.
- Results are per platform manifest (`scans.digest`), and `scans.image` is what the tags point at. `noteCritical` reports a vulnerability once per repository.

Garbage collection (`internal/registry/gc.go`): `POST /api/maintenance/gc` (admin) starts one background run, `GET` returns its progress or the last result (kept in the `settings` table as `gc_last`). `deleting` is true only while files of `current` are being deleted; otherwise it is being checked. `log` names every tag, manifest and layer (last 5000 lines, `?log_after=n` for the new ones). Report-only unless `?remove=true`; `?repository=` limits it; `?untagged=true` also collects images no tag leads to (off: they count as in use). The schedule for automatic (deleting) runs is set in the web UI, not by environment variables: `GET`/`PUT /api/maintenance/gc/schedule`, stored in the `settings` table (`gcschedule.go`). A run missed by more than an hour moves to the same time the next day.
- Round trips, not bandwidth, decide how long it takes. `manySmallCalls` reserves one connection (`PoolStorageDriver.Pipeline`, one slot of the long-operation budget) per repository, and calls made with its context share it, 32 at a time through `forEach`. Pools of one or two connections keep the old way: two at a time, a connection per call. A call whose connection dies is repeated once on a pooled one. Use the same for other jobs with many small calls, and `SetLatency` of `sftptest` to test them.
- An outage between deleting a tag file and its database row leaves a row without a manifest. It is told apart from other missing manifests by its `released_manifests` note, and the next run finishes the job (`dropHalfRemoved`).
- Per repository, because blobs are stored per repository. Mark reads every manifest from storage (tags always from the tag file, never the database row, which can be out of date); any digest mentioned anywhere in a kept manifest is in use, and a manifest whose `subject` is in use is kept. The `layers` table is never consulted: it is incomplete for older pushes and empty for multi-arch tags.
- If a manifest cannot be read or is not JSON, or the database has tags while storage lists none, the repository is skipped with an error and nothing in it is deleted.
- Objects newer than `gcMinAge` (24 h), or that a client pushed, pulled, asked about (HEAD) or referenced within that time, are kept. That covers docker skipping the upload of a layer it was told exists. New code that tells a client a blob exists must call `touchObject` before checking.
- `sweepObject` marks an object before looking at the note, `touchObject` notes before looking at the mark. Keep that order. A manifest PUT whose layer was collected anyway is refused with `MANIFEST_BLOB_UNKNOWN`.

Tag rules (`internal/registry/tagpolicy.go`): `GET`/`PUT /api/maintenance/tag-policy` (admin), stored in `settings`, edited on the Cleanup page. Off by default except that `latest` is protected.
- `keep_last` is applied inside a garbage collection run (`GCOptions.Policy`, a snapshot taken at the start), so a preview shows the space really freed. Images are ranked by push time; what a tag points at comes from storage, the database only supplies the time. An image is kept, and not counted, when a time is uncertain (tag missing from the database, or its row names another digest). Images pushed within 24 h, protected or immutable tags, excluded repositories and platforms of a kept index stay too.
- Removal order per image: tags (`removeExpired`), then its digest files. It stops as soon as somebody pushed the image again. 
- `immutable_tags`: a push with other content and any tag or image delete answer 409; deleting the whole repository is still allowed. If the rules cannot be read, pushes and cleanups fail instead of running without protection.

`POST /api/maintenance/sync-tags` (admin) reports tags that exist only in storage or only in the database; `?repository=group/repo` limits it, `?apply=true` adds the missing database rows. It never deletes. Versions up to v1.3.0 deleted only the database row of a tag, so their "deleted" tags show up as `storage_only`.

Superseded tag versions: re-pushing a tag while the previous version is still uploading cancels the older job (`supersedeLocked` cancels an in-flight attempt) so it is never committed after the newer one. The spool's queue order is `Job.Seq`, not `CreatedAt`, so a clock that steps backwards cannot reorder recovered jobs; `Seq` only matters on recovery from disk, which the spool package covers directly.

### Database
SQLite via `mattn/go-sqlite3`. Schema auto-created on startup in `internal/database/database.go`. Tables: users, images, repositories, layers, manifests, groups, settings (key/JSON value), access_tokens, activity, pulls, webhooks, trash, copy_missing, scans (`schema.go`). Times in the newer tables are written with `timeText`, so that they sort as text. Foreign keys are not enforced (enabling them would make the `images` rebuild migration cascade), so deletes remove child rows explicitly. On first run user `admin` is seeded with a random password written to `<data>/initial-admin-password` (0600, never logged). `users.token_version` is bumped on password change and logout; `auth.JWTMiddleware` re-reads the user on every request (`auth.SetUserLookup`, wired in `main.go`) and rejects tokens with an old version, taking role and name from the database.

### Security invariants
- Every name from a request that becomes a storage path goes through `registry.ValidateRepoName` / `ValidateGroupName` / `ValidateTag`. `r.URL.Path` is already percent-decoded: never decode it again (`url.QueryUnescape` on it turned `%252e%252e` into `..`). The SFTP driver's `registrySubdir` refuses anything outside `registry/` as a last line of defence.
- Client addresses come from `netutil.ClientIP` (rightmost untrusted `X-Forwarded-For` hop, `TRUSTED_PROXIES`), never from the leftmost header entry.

### Images without a group
Old versions accepted pushes without a group. Those tags have the name of a group and belong to no repository; the web UI and `GET /api/groups/{group}/repositories/_/tags` show them under the reserved repository name `_`, which no real repository can have.

### Frontend
React 18 SPA with Vite. Routes defined in `src/App.jsx`; admin pages are listed in `ADMIN_PAGES` there and in the `SECTIONS` of `Shell.jsx` (one navigation entry per section, a tab per page). API client in `src/services/api.js` (Axios with JWT interceptor). The design system is described in `DESIGN.md` in the repository root: read it before changing anything visual. Colour tokens for light and dark are in `src/tokens.css`, and the website on `gh-pages` uses a copy of that file; `npm run check:design` (also in CI) compares them. Styling is one hand-written stylesheet (`src/index.css`); fonts and icons are npm packages, and nothing loads from a CDN (the CSP in `nginx.conf.template` forbids it). `public/theme.js` sets the theme before the first paint and is a separate file because the CSP blocks inline scripts. Shared controls are in `src/components/ui.jsx`; lists that can grow use `useListView` (`src/hooks/`), which keeps search, sorting and page in the address; use `useFeedback()` (`Feedback.jsx`) for confirmations and messages, not `window.confirm`/`alert`. `DigestMark` draws an image digest as a container stack, so tags of the same image look the same. In production, Nginx serves the SPA and proxies `/api/*` and `/v2/*` to the backend (template in `nginx.conf.template`, substituted by `docker-entrypoint.sh`).

### Registry protocol details
- Chunked blob uploads use HMAC-signed state tokens in `Location` headers (no server-side session storage).
- Manifest lists (multi-arch / OCI index) are supported — layer sizes are aggregated from child manifests.
- The registry sends `100 Continue` for expects and supports nginx chunked transfer encoding.

## Key Environment Variables

| Variable | Required | Default | Notes |
|---|---|---|---|
| FTP_HOST, FTP_PORT, FTP_USERNAME, FTP_PASSWORD | Yes | — | SFTP server credentials |
| JWT_SECRET | Recommended | generated once into `<data>/jwt-secret` | 32+ char random string |
| TRUSTED_PROXIES | No | — (loopback + private ranges always trusted) | Extra proxy CIDRs whose `X-Forwarded-For` entries are believed; added to the defaults; invalid value is fatal |
| CORS_ORIGINS | No | localhost:8080 | Comma-separated allowed origins |
| PORT | No | 5000 | Backend listen port |
| SFTP_SYNC_UPLOAD | No | false | Wait for SFTP before responding (otherwise spool + background upload) |
| SPOOL_DIR | No | `<data>/spool` | Durable local copies of pushed blobs/manifests awaiting upload. Must not overlap READ_CACHE_DIR, and neither may *contain* the data dir that holds `refity.db` (they may live inside it, which is the default). Startup refuses otherwise |
| SPOOL_MAX_BYTES | No | 20GiB | Pending spool bytes before commits fall back to sync upload (0 = unlimited) |
| UPLOAD_WORKERS | No | 4 | Background upload workers (capped at SFTP pool size) |
| READ_CACHE_DIR | No | `<data>/cache` | Read-through cache of pulled blobs |
| READ_CACHE_BYTES | No | 5GiB | Read cache budget, LRU eviction (0 = disabled) |
| SFTP_STALL_TIMEOUT | No | 60s | Abort and replace an SFTP connection with no progress for this long (0 = off) |
| SFTP_PARALLEL_THRESHOLD | No | 8MiB | Blobs at least this size upload over several connections (0 = off) |
| SFTP_ACQUIRE_TIMEOUT | No | 30s | Max wait for a pooled SFTP connection; afterwards the call fails (503 to clients) |
| STREAM_WRITE_TIMEOUT | No | 5m | Abort a blob download whose client accepts no data for this long (frees its SFTP connection) |
| SPOOL_MIN_FREE_BYTES | No | 2GiB | Below this free space on the spool volume (shared with refity.db), commits upload synchronously |
| BACKEND_UPSTREAM | No | backend:5000 | Frontend container → backend address |

## CI/CD

`GET /healthz` (no login, also proxied by nginx, used by the image's `HEALTHCHECK`) is 503 only when the database fails; an unreachable Storage Box is reported as `storage: unavailable` with 200, because the service still works from spool and cache. That field can lag up to 5 minutes (the pool's keepalive) when nothing uses the storage.

`.github/workflows/test.yml` runs vet, tests and the frontend build on pull requests and `master`, and before every release. GitHub Actions (`.github/workflows/docker-publish.yml`) builds and pushes `troke12/refity-backend`, `troke12/refity-frontend` and `troke12/refity-scanner` to Docker Hub on `v*` tags.
