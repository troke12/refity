# Security

## Production checklist

Before deploying to production:

1. **Leave `JWT_SECRET` empty, or set a random one**  
   If unset, a random secret is generated once and kept in `<data>/jwt-secret` (mode 0600), so it
   survives restarts; anyone who can read the data volume can then forge tokens, so protect that volume
   or set the variable from a secrets manager (`openssl rand -hex 32`).

   Until December 2026 `.env.example` contained a sample value. If your `.env` still has
   `JWT_SECRET=your-long-random-secret-at-least-32-chars`, anybody can sign in as admin: delete the line
   and restart. Everybody then has to sign in again.

2. **Set `CORS_ORIGINS`**  
   Comma-separated list of allowed frontend origins (e.g. `https://registry.example.com`). Prevents unauthorized sites from calling your API with user credentials.

3. **Set `FTP_KNOWN_HOSTS`**  
   Path to an SSH `known_hosts` file so the SFTP client verifies the server host key. Without this, connections are vulnerable to MITM. Example:
   ```bash
   ssh-keyscan -t rsa,ecdsa,ed25519 your-sftp-host >> /etc/refity/known_hosts
   export FTP_KNOWN_HOSTS=/etc/refity/known_hosts
   ```

4. **Change the initial admin password**  
   On first run user `admin` gets a random password, written to `<data>/initial-admin-password`
   (mode 0600, never logged). Log in, change it (12+ characters), and delete the file.

5. **Keep the backend behind the bundled proxy**  
   `/v2/*` requires HTTP basic auth with a Refity account or an access token: every account may pull,
   only `admin` accounts may push or delete, and a token may do what it was created for. Publish only the frontend (nginx) port; the compose file binds the
   backend to `127.0.0.1`. Login rate limits key on the client address taken from `X-Forwarded-For`
   only when the request comes from a trusted proxy (loopback and private ranges, plus anything in
   `TRUSTED_PROXIES`). If a CDN such as Cloudflare sits in front, add its ranges to `TRUSTED_PROXIES`
   and configure the proxy in front of nginx (e.g. Caddy `trusted_proxies`) to keep the CDN's
   `X-Forwarded-For`; otherwise all clients behind one edge share one rate-limit bucket.

6. **Give machines access tokens, not accounts**  
   Create them in the web UI under **Security > Tokens**, limited to the repositories they need. Only a
   hash is stored, and a token can never delete anything. The token of the vulnerability scanner can pull
   every image; keep it in `.env` only.

7. **Protect the storage server**  
   Database backups in `registry/.backup/` contain password hashes, webhook URLs and the passwords of the
   second storage and of Docker Hub, and are not encrypted.

8. **Mind private Docker Hub images**  
   Everybody who may pull from Refity can also pull the private images of the Docker Hub account entered
   for the cache.

9. **Secrets**  
   Do not commit `.env`. Use a secrets manager or env injection in your deployment. Do not log passwords or tokens.

## Upgrading from 1.2.x

- The backend now runs as uid 10001. On start it takes ownership of `/app/data` (and `SPOOL_DIR` /
  `READ_CACHE_DIR`); any other file you mount and the server reads, such as `FTP_KNOWN_HOSTS`, must be
  readable by that uid (e.g. mode 0644).
- Only `admin` accounts can push. Since v1.5.0, give CI an access token that may push instead.
- Logging out ends every session of that account, not just the current browser.
- Repositories must be `group/name`. Repositories created earlier with other shapes (one word, or
  deeper than two segments) can still be pulled; deep ones can no longer be deleted through the UI,
  one-word ones are deleted without touching a group of the same name.
- The repository/group API no longer decodes names twice; clients must percent-encode once (the UI
  already does).

## Addressed vulnerabilities

- **Storage wipe via repository delete**: `DELETE /api/repositories/{name}` decoded the name twice, so
  `%252e%252e` became `..` and the recursive remote delete removed the whole storage root. Names are now
  validated everywhere they become paths, only repositories known to the database can be deleted, and
  the SFTP driver refuses any folder operation outside `registry/`.
- **Registry authorization**: `/v2/` checked the password but not the role; pushes now require `admin`.
- **Rate-limit bypass**: the client address was the leftmost (client-written) `X-Forwarded-For` entry.
- **Sessions**: tokens are re-checked against the database on every request, so logout, password
  change, deleted users and role changes take effect immediately; minimum password length is 12.
- **Resource limits**: manifest uploads are capped at 4 MiB; failed-login tracking forgets old entries.
- **Hardening**: unknown usernames cost one bcrypt like wrong passwords (no timing oracle), backend runs as uid
  10001, CSP/HSTS headers, SRI on CDN stylesheets, initial admin password no longer logged,
  dependencies updated (golang-jwt CVE-2025-30204, Go 1.26, react-router 7, vite 8).

- **JWT secret**: Now configurable via `JWT_SECRET`; no hardcoded production secret.
- **CORS**: Configurable via `CORS_ORIGINS` for production origins.
- **SSH host key**: Optional `FTP_KNOWN_HOSTS` enables host key verification; otherwise MITM is possible on SFTP.
- **Path traversal**: Repository and manifest reference from URLs are validated; local storage driver rejects paths that escape its root.
- **Sensitive logging**: Removed log lines that could reveal token presence or internal IDs.

## Reporting vulnerabilities

Please report security issues privately (e.g. GitHub Security Advisories or a private contact), not in public issues.
