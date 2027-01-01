# Running in a container

One image, `ghcr.io/danielblei/rabbithole`, runs the same way on a laptop, a VM or a managed
platform. Only the settings around it change.

| Where | Store | Start here |
|---|---|---|
| Your machine | SQLite volume, or Postgres | [Local](#local) |
| A VM (EC2, Compute Engine, a VPS) | SQLite volume, or Postgres | [VM or EC2](#vm-or-ec2) |
| Cloud Run | Postgres only | [Cloud Run](#cloud-run) |
| ECS Fargate | Postgres only | [ECS and Kubernetes](#ecs-and-kubernetes) |
| Kubernetes | Postgres, or a persistent volume | [ECS and Kubernetes](#ecs-and-kubernetes) |
| Lambda | Not supported | [Why not](#lambda) |

**Run exactly one container per store.** Sessions and ingest runs live in the process, so a second
one is never a way to scale. See [store.md](store.md#one-writer-at-a-time).

## Local

You need Docker with Compose. In a checkout, or a folder holding
[compose.yaml](../compose.yaml):

```sh
docker compose up -d       # start, then open http://localhost:8080
docker compose logs -f     # follow the log
docker compose down        # stop; your data stays in a volume
```

`make up`, `make logs` and `make down` do the same with an image built from your checkout.

`down --volumes` deletes the data. The port is open to this machine only; set `RABBITHOLE_PORT`
to use another one, and `TZ` (for example `Europe/London`) for your time zone.

Settings go in `.env` beside `compose.yaml` ([.env.example](../.env.example) lists them).
A checkout's `.env` is shared with the binary, so a `RABBITHOLE_DB` naming a file on your machine
has to be removed: that path does not exist in the container.

Without Compose:

```sh
docker run -d --name rabbithole -p 127.0.0.1:8080:8080 -v rabbithole:/data \
  --add-host host.docker.internal:host-gateway \
  ghcr.io/danielblei/rabbithole
```

Always mount `/data`. Without it the store is deleted with the container.

## Models on your machine

Inside a container `localhost` is the container itself, so the default Ollama address finds
nothing. Pick one:

**A model server on the same machine.** In Settings → Scoring, set **Server address** to
`http://host.docker.internal:11434`, or your vLLM port. On Linux, Ollama listens on `127.0.0.1`
only, which containers cannot reach. Open it with `sudo systemctl edit ollama.service`:

```ini
[Service]
Environment="OLLAMA_HOST=0.0.0.0:11434"
```

then `sudo systemctl daemon-reload && sudo systemctl restart ollama`. Check that a container
reaches it:

```sh
docker run --rm --add-host host.docker.internal:host-gateway busybox \
  wget -qO- http://host.docker.internal:11434/api/version
```

Ollama has no login and now listens on your whole network, so block port 11434 from other machines
in your firewall. Fedora Workstation usually leaves it open: look for `1025-65535/tcp` in
`sudo firewall-cmd --list-ports`.

**The same, on Linux, without opening Ollama.** Share the host's network, and the defaults work:

```sh
docker run -d --name rabbithole --network host -v rabbithole:/data \
  ghcr.io/danielblei/rabbithole serve --addr 127.0.0.1:8080
```

**No model.** Choose the **Keywords** provider.

A hosted endpoint needs nothing special: set its address, and its key as
`RABBITHOLE_INFERENCE_API_KEY` in `.env`.

## Choosing a store

**SQLite** is the default and needs no setup. It lives in the `/data` volume.

**Your own Postgres** (RDS, Cloud SQL, Supabase) is an address and a password in `.env`:

```sh
RABBITHOLE_DB=postgres://YOUR-USER@YOUR-DB-HOST:5432/YOUR-DB
RABBITHOLE_DB_PASSWORD=YOUR-DB-PASSWORD
```

Put a value in single quotes if it holds `$` or `#`. For certificate checks, see
[configuration.md](configuration.md#tls). Connect directly or through a session-mode pooler: a
transaction-mode pooler breaks the lock that keeps a second server out.

**Postgres beside the app** adds a profile. Copy the address as it is and choose a password:

```sh
COMPOSE_PROFILES=postgres
RABBITHOLE_DB=postgres://rabbithole@postgres:5432/rabbithole?sslmode=disable
RABBITHOLE_DB_PASSWORD=YOUR-DB-PASSWORD
```

`sslmode=disable` is fine here because the traffic never leaves the machine. Postgres keeps the
password it first started with, so changing it later takes an `ALTER ROLE` as well.

### Backup

SQLite, with the app stopped so the copy is complete:

```sh
docker compose stop rabbithole
docker run --rm -v rabbithole_data:/data:ro -v "$PWD":/out busybox \
  tar czf /out/rabbithole-backup.tgz -C /data .
docker compose start rabbithole
```

The archive holds your login hash and any API key saved in Settings, so keep it private. For the
Postgres profile, use `docker compose exec postgres pg_dump -U rabbithole rabbithole > backup.sql`.

### Upgrade

```sh
docker compose pull && docker compose up -d
```

Set `RABBITHOLE_VERSION` in `.env` (for example `v0.4.0`) to stay on one release. Back up first: an upgrade can change the
database, and an older version may then refuse it.

## HTTPS and `--insecure-http`

The image starts `serve` with `--insecure-http`. It turns nothing off inside the app: the login
works as usual. It only says that plain HTTP on the container's port is intended, because
something in front handles HTTPS. `serve` would otherwise refuse to start, since a container has to
listen on more than `127.0.0.1` to be reached at all.

Compose publishes the port to your own machine only, so nothing crosses a network unencrypted. Do
not publish it wider (`-p 8080:8080`) without HTTPS in front.

## Allowed hosts

The image and `compose.yaml` answer only to `localhost` and `127.0.0.1`, so another website cannot
reach the app through your browser by pointing its own name at your machine. To use another name,
set `RABBITHOLE_ALLOWED_HOSTS` in `.env` (Compose) or pass `--allowed-hosts` to `serve`. Any other
name gets `403 Host not allowed`. The health checks answer to any name.

If you replace the image's arguments, as the managed platforms below do, the check is off unless
you pass `--allowed-hosts` yourself.

## VM or EC2

Use the same `compose.yaml`, and bring your own HTTPS. Leave port 8080 closed to the internet.

1. **Create the login before it is reachable.** Until then, whoever opens the page first owns it:

   ```sh
   docker compose run --rm rabbithole auth reset --username YOUR-NAME
   ```

2. Put a proxy or load balancer with a certificate in front. Caddy on the VM, for example, is two
   lines and renews the certificate itself:

   ```
   YOUR-DOMAIN {
       reverse_proxy 127.0.0.1:8080
   }
   ```

3. Tell the app its name and to trust that proxy. Set `RABBITHOLE_ALLOWED_HOSTS=YOUR-DOMAIN` in
   `.env`, and add `- --trusted-proxies=172.16.0.0/12` under `command:` in `compose.yaml`. That
   range fits a proxy on the same machine; for one elsewhere, put its address there. If your Docker
   networks are not in `172.16.0.0/12`, use the subnet
   `docker network inspect rabbithole_default` shows.

4. Run `docker compose up -d`, log in, and check in the browser's developer tools that the
   `rh_session` cookie is marked `Secure`.

**Private instead.** Skip the proxy and reach it over
[Tailscale](https://tailscale.com/kb/1312/serve) with `tailscale serve --bg 8080`, or an SSH tunnel:
`ssh -L 8080:127.0.0.1:8080 your-vm`. No domain or open port is needed. `tailscale serve` is an
HTTPS proxy, so do step 3 for it, with your `ts.net` name; the SSH tunnel does not need it.

The data is in a Docker volume on the VM's disk, so include that disk in your snapshots.

## Managed platforms

These apply to all of them:

- **Use Postgres** unless the platform mounts a real persistent disk. A network file share is not
  safe for SQLite.
- **Use a hosted model endpoint** or Keywords. There is no Ollama next to the app.
- **Pass secrets as environment variables** from the platform's secret store:
  `RABBITHOLE_DB_PASSWORD` and `RABBITHOLE_INFERENCE_API_KEY`. A key pasted into Settings is written
  to `/data/.env` and lost with the container; `--no-env-write` switches that option off.
- **Create the login first**, from any machine that reaches the database:

  ```sh
  export RABBITHOLE_DB=postgres://YOUR-USER@YOUR-DB-HOST:5432/YOUR-DB
  export RABBITHOLE_DB_PASSWORD=YOUR-DB-PASSWORD
  rabbithole auth reset --username YOUR-NAME
  ```

- **Health checks:** `/readyz` for traffic, `/healthz` for restarts.
- **Behind a load balancer**, name its network in `--trusted-proxies`. Without it the login still
  works, but the cookie is not marked `Secure` and a lockout hits every visitor at once.

### Cloud Run

> These steps follow Google's documentation but have not been tried on a live project yet. Please
> open an issue if one is wrong.

Cloud Run has no durable disk, so it needs Postgres. It also needs one instance that is always on
with its CPU allocated, because ingest runs between requests.

```sh
gcloud run deploy rabbithole \
  --image ghcr.io/danielblei/rabbithole:VERSION \
  --region REGION \
  --scaling 1 --no-cpu-throttling --memory 512Mi --port 8080 \
  --add-cloudsql-instances PROJECT:REGION:INSTANCE \
  --set-env-vars 'RABBITHOLE_DB=postgres://YOUR-USER@/YOUR-DB?host=/cloudsql/PROJECT:REGION:INSTANCE' \
  --set-secrets RABBITHOLE_DB_PASSWORD=YOUR-SECRET-NAME:1 \
  --args=serve,--addr=:8080,--insecure-http,--no-env-write,--store-wait=20m,--trusted-proxies=169.254.0.0/16 \
  --allow-unauthenticated
```

- The service account needs `roles/cloudsql.client` and `roles/secretmanager.secretAccessor`.
- `--allow-unauthenticated` lets your browser reach the login page. Create the login first.
- `--store-wait` lets a new instance start while the old one still holds the store. Until the old
  one stops, which can take about 15 minutes, visitors get a `503`.
- To avoid that wait on a planned deploy, stop the old instance first:
  `gcloud run services update rabbithole --region REGION --scaling=0`, then run the deploy above.
- `--trusted-proxies` is our best guess at the address Cloud Run connects from. After logging in,
  check in the browser's developer tools that the `rh_session` cookie is marked `Secure`. If it is
  not, the range is wrong.

### ECS and Kubernetes

Both can stop the old container before starting the new one, so `--store-wait` is not needed. Each
deploy has a short gap.

**ECS Fargate**, behind an Application Load Balancer with a certificate:

- desired count `1`, minimum healthy percent `0`, maximum percent `100`
- container port `8080`, health check path `/readyz`
- command `serve,--addr,:8080,--insecure-http,--no-env-write,--trusted-proxies,YOUR_VPC_CIDR`
- secrets from Secrets Manager, and RDS for the store

**Kubernetes**, for a Deployment behind an Ingress with TLS:

```yaml
spec:
  replicas: 1
  strategy:
    type: Recreate
  template:
    spec:
      securityContext:
        runAsNonRoot: true
        fsGroup: 65532 # lets the app write to a mounted volume
      containers:
        - name: rabbithole
          image: ghcr.io/danielblei/rabbithole:VERSION
          args: [serve, --addr=:8080, --insecure-http, --trusted-proxies=YOUR_POD_CIDR]
          readinessProbe:
            httpGet: { path: /readyz, port: 8080 }
          livenessProbe:
            httpGet: { path: /healthz, port: 8080 }
```

Set `RABBITHOLE_DB` and its password from a Secret, or mount a `ReadWriteOnce` volume at `/data`
for SQLite.

### Lambda

Not supported. Lambda freezes the process between requests, which stalls an ingest run, and starts
extra copies under load, which breaks the one-container rule. On AWS, use a small EC2 instance or
ECS Fargate.
