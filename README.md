# Refity

Docker private registry with **SFTP backend storage**.

Refity stores image blobs and manifests on any SFTP server (e.g. Hetzner Storage Box) while keeping the standard Docker Registry v2 API (`docker push` / `docker pull`).

![Dashboard](screenshot/dashboard.png)

<p align="center">
  <a href="https://hub.docker.com/r/troke12/refity-backend"><img alt="Docker pulls (backend)" src="https://img.shields.io/docker/pulls/troke12/refity-backend?style=flat-square"></a>
  <a href="https://hub.docker.com/r/troke12/refity-frontend"><img alt="Docker pulls (frontend)" src="https://img.shields.io/docker/pulls/troke12/refity-frontend?style=flat-square"></a>
  <a href="https://github.com/troke12/refity"><img alt="GitHub stars" src="https://img.shields.io/github/stars/troke12/refity?style=flat-square"></a>
  <a href="https://troke.id/refity/"><img alt="Website" src="https://img.shields.io/badge/website-troke.id%2Frefity-0066CC?style=flat-square"></a>
  <a href="https://troke.id/refity/docs.html"><img alt="Docs" src="https://img.shields.io/badge/docs-quickstart%20%2B%20api-004499?style=flat-square"></a>
</p>

## Documentation

- Docs: [troke.id/refity/docs.html](https://troke.id/refity/docs.html)
- Why SFTP (comparison): [troke.id/refity/compare.html](https://troke.id/refity/compare.html)
- Features: [troke.id/refity/features.html](https://troke.id/refity/features.html)

## Key features

- Docker Registry HTTP API v2 (`/v2/*`)
- SFTP storage backend
- Web UI + REST API (`/api/*`) with JWT auth
- Multi-arch support (manifest lists)
- Async upload (optional sync mode)
- Delete tags and images, with garbage collection that can be previewed and scheduled
- Tag rules: keep the newest images, protect tags, make tags immutable
- Health check at `/healthz`

## Quick start

```sh
git clone https://github.com/troke12/refity.git
cd refity
cp .env.example .env
docker-compose up -d
```

Open:

- Web UI and registry: [http://localhost:8080](http://localhost:8080) (`docker login localhost:8080`)
- Backend API: `127.0.0.1:5000` (loopback only; go through the frontend on 8080)

Default user: `admin`. Its random password is written on first start to
`/app/data/initial-admin-password` inside the backend container (mode 0600), not to the log:

```sh
docker compose exec backend cat /app/data/initial-admin-password
```

Log in, change the password (at least 12 characters), then delete that file. Only admins can push;
other accounts can pull.

## License

MIT. See `LICENSE`.

