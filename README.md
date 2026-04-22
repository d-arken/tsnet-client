# tsnet-client

A tiny TCP forwarder that joins a Tailscale or [Headscale](https://headscale.net/) tailnet in **userspace** mode, then proxies a single local port to an upstream address reachable over the tailnet.

Built for container platforms that forbid `NET_ADMIN` / TUN devices — Railway, Render, Fly (without elevated caps), etc. — where a standard `tailscaled` sidecar won't run.

It is deliberately minimal: one process, one listener, one upstream, no buffering shortcuts. If you've been bitten by half-close / large-response bugs in other userspace tunnels, this is the smallest amount of code that does the right thing.

---

## Why not X?

- **`tailscaled` in the container** — needs `NET_ADMIN` + `/dev/net/tun`, which most PaaS providers block.
- **Tailscale userspace + SOCKS5** — works for HTTP, breaks for Postgres/MySQL clients that don't speak SOCKS5.
- **Railtail** — same idea, but has had long-standing issues with large responses / long-running connections. `tsnet-client` uses `io.Copy` both directions with half-close propagation and waits for *both* directions to drain before tearing the pair down.

---

## Quick start — Railway

1. **Create a Tailscale/Headscale auth key** (reusable + ephemeral recommended; tag it for ACLs).
2. **Deploy the image** on Railway:
   - New Service → **Deploy from Docker image**
   - Image: `ghcr.io/d-arken/tsnet-client:latest`
3. **Set variables:**
   | Variable | Example | Required |
   |---|---|---|
   | `TS_AUTHKEY` | `tskey-auth-…` (or your Headscale pre-auth key) | yes |
   | `TS_TARGET` | `dev-ai-apps.cmqi….us-east-1.rds.amazonaws.com:5432` | yes |
   | `TS_CONTROL_URL` | `https://tail.example.com` | Headscale only |
   | `TS_HOSTNAME` | `railway-sales-ai-db` | optional |
4. **Private networking:** enable "Private Networking" on the service so your app can reach it at `<service-name>.railway.internal:<PORT>`. Railway's `PORT` env var is honored automatically.
5. **App config:** point your app at the proxy, e.g. `DATABASE_URL=postgres://user:urlencoded_pw@tsnet-client.railway.internal:5432/db`.

> **URL-encode secrets in connection strings.** Passwords containing `@ : / ?` will break `asyncpg`/`pg` parsers otherwise.

---

## Environment variables

| Name | Default | Description |
|---|---|---|
| `TS_AUTHKEY` | **required** | Tailscale or Headscale auth key |
| `TS_TARGET` | **required** | `host:port` of the upstream (host must resolve on the tailnet — so either a tailnet DNS name or a plain IP reachable via a subnet router) |
| `LISTEN_ADDR` | `[::]:5432` | Local bind address. Overridden by `PORT` if set. |
| `PORT` | *(unset)* | Set by Railway; replaces the port of `LISTEN_ADDR`. |
| `TS_HOSTNAME` | `tsnet-client` | Tailnet node name |
| `TS_CONTROL_URL` | *(unset)* | Point at your Headscale control server (e.g. `https://tail.example.com`) |
| `TS_EPHEMERAL` | `true` | Node deregisters on shutdown. Set `false` with `TS_STATE_DIR` to persist identity across restarts. |
| `TS_STATE_DIR` | *(unset)* | State directory — required when `TS_EPHEMERAL=false`. Mount a Railway volume here. |
| `DIAL_TIMEOUT` | `30s` | Upstream dial timeout |

---

## Local development

```bash
# One-time: generate go.sum
go mod tidy

# Build
go build -o tsnet-client .

# Run
TS_AUTHKEY=tskey-auth-... \
TS_TARGET=10.20.101.10:5432 \
LISTEN_ADDR=127.0.0.1:5432 \
./tsnet-client
```

Or with Docker:

```bash
docker build -t tsnet-client .
docker run --rm -p 5432:5432 \
  -e TS_AUTHKEY=tskey-auth-... \
  -e TS_TARGET=10.20.101.10:5432 \
  tsnet-client
```

---

## Container image

Published on every tag and on pushes to `main`:

```
ghcr.io/d-arken/tsnet-client:latest
ghcr.io/d-arken/tsnet-client:<semver>
ghcr.io/d-arken/tsnet-client:sha-<shortsha>
```

Multi-arch: `linux/amd64`, `linux/arm64`. The final image is `distroless/static:nonroot` — ~25 MB, no shell, no package manager.

---

## Headscale ACL example

Tag your Railway node on auth-key creation (`tag:railway`) and allow only the upstream:

```hujson
{
  "tagOwners": {
    "tag:railway": ["autogroup:admin"],
  },
  "acls": [
    {
      "action": "accept",
      "src": ["tag:railway"],
      "dst": ["10.20.101.10:5432"],
    },
  ],
}
```

Grant route approval for the subnet router advertising the RDS CIDR, then Railway → subnet router → RDS traffic stays on-tailnet end to end.

---

## Releasing

Tag and push:

```bash
git tag v0.1.0
git push origin v0.1.0
```

GitHub Actions builds `linux/amd64` + `linux/arm64` images and pushes to GHCR under the semver tag, plus `latest` on the default branch.

---

## License

MIT — see [LICENSE](LICENSE).
