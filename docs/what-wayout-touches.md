# What Wayout touches

Everything Wayout reads, calls, sends or writes outside its own process is
listed here. Every change that adds something to this list updates this page in the
same pull request.

## Files read

Wayout can read these files for a process, under `WAYOUT_PROC_ROOT`
(default `/proc`). Each one describes the network namespace the process is
in. PID 1 gives the host's namespace, and a container's main process gives
that container's. Only `wayout snapshot` reads them so far: for PID 1 and for
the main process of every running container.

- `<pid>/net/nf_conntrack`: the namespace's connection-tracking table, to see
  which connections leave it and where they go. Wayout keeps IPv4 TCP, UDP
  and ICMP entries and skips the rest.
- `<pid>/net/dev`: byte and packet counters for each network interface in the
  namespace, to measure traffic and spot tunnel interfaces.

## Docker API endpoints

Wayout talks to the Docker API at `DOCKER_HOST`, over the Unix socket by
default or over TCP for `tcp://` addresses. It pins API version 1.44, so it
needs Docker 25 or later, and it only ever sends `GET` requests.

| Endpoint | What Wayout keeps |
| --- | --- |
| `GET /v1.44/containers/json?all=true` | The ID of every container, running or stopped. |
| `GET /v1.44/containers/{id}/json` | The container's name, status, main process ID, network mode (such as `bridge`, `host` or `container:<id>`), its IPv4 address on each network, and its proxy environment variables. |
| `GET /v1.44/networks` | Each network's name, driver, whether it is internal, and its subnets. |

The daemon sends more than this in each response, including every environment
variable of every container, which often holds passwords and API keys. Wayout
discards everything it doesn't keep as it decodes each response. Of a
container's environment it keeps only `HTTP_PROXY`, `HTTPS_PROXY`,
`ALL_PROXY` and their lowercase forms, with any `user:password@` removed from
their values, and it never logs them.

Access to the Docker socket is equivalent to root on the host: anything that
can reach it can start a privileged container. Mounting the socket with `:ro`
doesn't change this, because a read-only mount still lets a program connect
to the socket and send any request. To limit what Wayout can do, put a
filtering socket proxy in front of the daemon and point `DOCKER_HOST` at it.
With
[Tecnativa's docker-socket-proxy](https://github.com/Tecnativa/docker-socket-proxy),
Wayout needs `CONTAINERS=1` and `NETWORKS=1`, with `POST=0` (the default) so
the proxy refuses every request that isn't `GET` or `HEAD`. `CONTAINERS=1`
isn't read-only, though: it allows every `GET` under `/containers`. That
includes reading logs, copying files out, exporting a container's whole
filesystem, and attaching to a running container's input over a websocket
(`GET /containers/{id}/attach/ws?stdin=1`), which can type commands into a
container started with `-it`. Wayout sends none of these. This is read from
the proxy's configuration and the Docker API reference, and hasn't been tested
against a running proxy yet.

## Outbound requests

For each request: who it goes to, how often, and what it reveals.

Nothing yet.

## Probes

Nothing yet.

## Files written

`wayout snapshot --raw <folder>` writes a snapshot into `<folder>`, which
must be new or empty. Nothing else is written, not even temporary files, so
it works on a read-only root filesystem as long as `<folder>` is mounted.
Folders are created with mode `0700` and files with `0600`.

- `proc/<pid>/net/nf_conntrack` and `proc/<pid>/net/dev`: byte-for-byte
  copies of the files above, for PID 1 and for each running container's main
  process. A container that stops before its files are read is skipped with
  a warning. If PID 1's files are missing, the snapshot fails.
- `docker/containers.json`, `docker/containers/<id>.json` and
  `docker/networks.json`: what Wayout keeps from each Docker API response
  above, re-encoded in the same JSON shape. The daemon's responses are never
  written as they arrive, so the other environment variables, labels and
  command lines in them never reach the folder.

`--raw` means the snapshot isn't sanitised. The proc files hold the server's
real IP addresses and every public address its connections go to, and the
Docker files hold container names and the proxy variables above. Don't
share or commit a raw snapshot. Plain `wayout snapshot` refuses to run until
sanitised snapshots exist.

If writing fails partway, Wayout removes the `proc` and `docker` folders it
created, so a partial snapshot isn't left behind.

Wayout keeps its database in `WAYOUT_DATA_DIR` (default `/data`), which must
be a folder that already exists, mounted from the host. No command opens the
database yet. When it is opened, Wayout writes these files there, all with
mode `0600`:

- `wayout.db`: the SQLite database, created if it doesn't exist.
- `wayout.db-wal` and `wayout.db-shm`: SQLite's write-ahead log and its
  index. They exist while the database is open, and SQLite removes them when
  it is closed cleanly. If Wayout stops without closing it, they stay, and
  SQLite replays the log the next time Wayout opens the database.

SQLite writes nothing else, not even temporary files: sorts and temporary
tables are kept in memory, so the database works on a read-only root
filesystem. Keep the folder on a local disk, because SQLite's write-ahead log
doesn't work over a network filesystem.

## What is not recorded

Wayout doesn't record anything yet.
