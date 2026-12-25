# Self-hosting the web console

**English** · [Русский](self-hosting.ru.md)

[Home](../README.md) · [Features and flags](web-features.md)

## Run locally

Install the [Go version in go.mod](../go.mod) and run the server from the repository root. The web interface is already built. See [Contributing](../CONTRIBUTING.md) to rebuild it.

```sh
go run ./cmd/nodus
```

Open [127.0.0.1:8080](http://127.0.0.1:8080) and import a kubeconfig or [try the sample cluster](../README.md#try-it-without-a-cluster). If the port is busy, change the bind address, allowed Host and Origin together.

```sh
go run ./cmd/nodus --listen=127.0.0.1:8090 \
  --allowed-hosts=127.0.0.1:8090 \
  --allowed-origins=http://127.0.0.1:8090
```

## Docker

The container runs as UID and GID 10001. A named volume keeps connections across restarts. Nodus listens on all interfaces inside the container, so publish the port only on the host's loopback interface.

```bash
docker build -t nodus:local .
docker volume create nodus-data
docker run --rm -it \
  --name nodus \
  -p 127.0.0.1:8080:8080 \
  -v nodus-data:/data \
  nodus:local
```

### Mount kubeconfigs

Prepare a `mounts` directory with trusted kubeconfigs readable by the container user. Stop the previous container before running this example. The API endpoint must be reachable from inside the container, where `127.0.0.1` refers to the container itself.

```bash
docker run --rm -it \
  --name nodus \
  -p 127.0.0.1:8080:8080 \
  -v nodus-data:/data \
  -v "$(pwd)/mounts:/mounts:ro" \
  nodus:local
```

The server scans `./mounts` locally or `/mounts` in Docker. Override the location with `--mounts-dir`. It recognizes `config`, `kubeconfig`, `*.yaml` and `*.yml` at the top level and `config` or `kubeconfig` in subdirectories. Select a mount when adding a connection or inspect `GET /api/v1/mounts`.

## Access and storage

- The console is designed for one operator. It has no built-in user login. Host, Origin, session cookie and CSRF checks do not authenticate users. For remote access, enforce authentication and TLS at a proxy, restrict direct access to the server port and set `--secure-cookie` for HTTPS.
- The data directory (`--data-dir`, default `./data` locally or `/data` in Docker) contains SQLite data and imported credentials under `credentials/`. The application stores these files unencrypted. Restrict access to the directory and backups. New storage directories use mode `0700` and credential files use `0600`.
- The console starts in read-only mode. Writes, Pod terminals, port forwarding, Prometheus and Loki are [separate options](web-features.md).
