# Refity

Docker private registry with **SFTP backend storage**.

Refity stores image blobs and manifests on any SFTP server (e.g. Hetzner Storage Box) while keeping the standard Docker Registry v2 API (`docker push` / `docker pull`).

![Repositories by group, with recent pushes](screenshot/dashboard.png)

![One image: settings, layers with sizes, platform and pulls](screenshot/image.png)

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
- Access tokens for build servers and machines, limited to repositories and revocable one by one
- Image details: layers, sizes, environment, command, ports, labels and Git commit; compare two tags
- Promote or roll back by pointing a tag at another image, without a pull or push
- Trash: deleted tags, images and repositories can be restored for a number of days
- Garbage collection that can be previewed and scheduled, with a log of what it deletes
- Tag rules: keep the newest and recently pulled images, protect tags, make tags immutable
- History of who pushed, deleted or changed what, and pull counts per image
- Webhooks for deployments, Discord and Slack, also for storage problems
- Daily database backups to the same storage, with a restore command
- Second copy of all images on another SFTP server, updated daily
- Docker Hub cache: pull public images through Refity and keep what you use
- Vulnerability scan with Trivy, as an optional container
- Health check at `/healthz`

## Quick start

```sh
git clone https://github.com/troke12/refity.git
cd refity
cp .env.example .env   # fill in the SFTP server
docker compose up -d
```

Open:

- Web UI and registry: [http://localhost:8080](http://localhost:8080) (`docker login localhost:8080`)
- Backend API: `127.0.0.1:5000` (loopback only; go through the frontend on 8080)

Default user: `admin`. Its random password is written on first start to
`/app/data/initial-admin-password` inside the backend container (mode 0600), not to the log:

```sh
docker compose exec backend cat /app/data/initial-admin-password
```

Log in, change the password (at least 12 characters), then delete that file. Admins can push; other
accounts can pull. For build servers and other machines, create a token under **Security** instead of
handing out the admin password:

```sh
echo "$REFITY_TOKEN" | docker login localhost:8080 -u jenkins --password-stdin
```

## Optional parts

All of these are off at first and are set up in the web UI:

- **Storage > Docker Hub:** then `docker pull localhost:8080/hub/nginx:1.27` fetches from Docker Hub once and
  from your storage afterwards.
- **Storage > Second copy:** enter another SFTP server, best with another provider. If the first one is lost,
  put the second into `.env` and start again.
- **Security > Vulnerabilities:** shows two lines for `.env`; `docker compose up -d` then also starts the
  scanner. It needs about 2 GB of disk space, and 1.5 GB more once an image contains Java.

## Restore the database

Refity backs up its database (accounts, tokens, settings, history) to the storage server every day; see
**Storage > Backups**. The images are on the storage server already. To go back to a backup, also on a new
server that has only the `.env` file:

```sh
# if your docker-compose.yml calls the service refity-backend, use that name
docker compose stop backend
docker compose run --rm backend ./server restore latest   # or a name from: ./server backups
docker compose up -d
```

## License

MIT. See `LICENSE`.

