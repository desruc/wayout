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

`wayout sanitise <raw-folder> <folder>` reads a raw snapshot that
`wayout snapshot --raw` wrote: the files listed under "Files written" below,
in `<raw-folder>`. It reads nothing else and doesn't change them.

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

### IP-echo providers, through a proxy probe

Each [probe](#probes), once something runs it, asks one IP-echo provider
which IP address the request arrives from. The request goes through the
endpoint being probed, never directly, so the provider sees the proxy's exit
IP, not the server's. The provider is picked at random from
`WAYOUT_IP_PROVIDERS_TUNNEL`, which defaults to:

| Provider | URL | Run by |
| --- | --- | --- |
| icanhazip | `https://icanhazip.com/` | Cloudflare |
| AWS checkip | `https://checkip.amazonaws.com/` | Amazon Web Services |
| ipinfo | `https://ipinfo.io/ip` | IPinfo |

Any `http://` or `https://` URL that answers with just an IP address works,
and setting the variable replaces the whole list.

- **How often:** a probe sends at most one request per protocol it tries,
  usually one in all, and an endpoint's result is reused for five minutes.
- **What is sent:** an HTTP/1.1 `GET` with `Host`,
  `User-Agent: curl/8.7.1` and `Accept: */*`, and no other headers, cookies
  or body. A provider URL with `user:password@` also sends that username and
  password in an `Authorization: Basic` header, which over `http://` the
  proxy can read. Redirects are not followed. The TLS handshake is Go's, not
  curl's, so a provider that fingerprints handshakes can tell the two apart.
- **What the provider learns:** the proxy's exit IP, and when something
  behind it checked.
- **What the proxy learns:** over `https://`, only the provider's name and
  port. Over `http://`, it sees the whole request and answer and could change
  the answer, so `https://` providers are the safer choice.
- Wayout doesn't look up the provider's name in DNS. The proxy does.
- `HTTP_PROXY`, `HTTPS_PROXY`, `ALL_PROXY` and `NO_PROXY` in Wayout's own
  environment are ignored for these requests.

## Probes

Nothing runs the prober yet. It probes the endpoint (an IP address and port)
it is given. A later version will give it only endpoints that other
containers already connect to.

A probe asks the endpoint to fetch an IP-echo URL (see
[Outbound requests](#outbound-requests)), first as an HTTP proxy and then as
a SOCKS5 proxy, and stops at the first protocol the endpoint answers as:

1. **HTTP proxy.** For an `https://` provider, Wayout sends `CONNECT` to the
   provider's host and port with only the `Host` and `User-Agent` headers,
   then talks TLS to the provider through the tunnel. For an `http://`
   provider, it sends the `GET` to the proxy with the full URL.
2. **SOCKS5 proxy,** without authentication, asking it to connect to the
   provider by name.

The result is one of:

- **Proxy:** an IP address came back, and that is the proxy's exit IP.
- **Proxy that needs a password:** an HTTP proxy answered `407`, or a SOCKS5
  proxy refused to work without a username and password. Wayout has none to
  send, so the exit IP is unknown.
- **Proxy whose check failed:** the endpoint answered as a proxy, but no IP
  address came back through it. The provider may be down, or the VPN behind
  the proxy may be. This covers a SOCKS5 proxy that completes the handshake,
  an HTTP proxy that answers `CONNECT` with `500`, `502`, `503` or `504`
  (tinyproxy sends `500` and gluetun `503` when they can't connect), and an
  `https://` provider that answers through the tunnel with something other
  than an IP address, such as an error or a redirect.
- **Not a proxy:** anything else, such as a refused connection or a
  `CONNECT` answered with any other status.
- **Not probed:** probing is off.

A web server that answers `CONNECT` with `500` or `503` shows as a proxy
whose check failed. With an `http://` provider, only `407` counts as a sign
of a proxy, because any other reply could come from the endpoint itself.

Each attempt gets 10 seconds, of which 5 to connect. A port that isn't a
proxy, such as a web UI, usually holds the SOCKS5 attempt for the full 10
seconds. Each endpoint's result, proxy or not, is kept for five minutes before
the endpoint is probed again.

With `WAYOUT_PROXY_PROBE=false`, Wayout connects to neither the endpoint nor
any provider, and the result is "not probed", meaning the endpoint may be a
proxy.

## Files written

`wayout snapshot <folder>` writes a sanitised snapshot into `<folder>`,
`wayout snapshot --raw <folder>` writes a raw one, and
`wayout sanitise <raw-folder> <folder>` writes a sanitised copy of a raw
snapshot. `<folder>` must be new or empty. Nothing else is written, not even
temporary files, so it works on a read-only root filesystem as long as
`<folder>` is mounted.

- `proc/<pid>/net/nf_conntrack` and `proc/<pid>/net/dev`: the files above,
  for PID 1 and for each running container's main process. A container that
  stops before its files are read is skipped with a warning. If PID 1's
  files are missing, the snapshot fails.
- `docker/containers.json`, `docker/containers/<id>.json` and
  `docker/networks.json`: what Wayout keeps from each Docker API response
  above, re-encoded in the same JSON shape. The daemon's responses are never
  written as they arrive, so the other environment variables, labels and
  command lines in them never reach the folder.

A raw snapshot holds byte-for-byte copies of the proc files, so it has the
server's real IP addresses and every public address its connections go to,
and its Docker files hold container names and the proxy variables above.
Don't share or commit a raw snapshot. Its folders are created with mode
`0700` and its files with `0600`, so only root can read it.

A sanitised snapshot replaces, consistently across every file:

- each public IP address with one from the documentation ranges
  (`192.0.2.0/24`, `198.51.100.0/24` and `203.0.113.0/24`, then
  `198.18.0.0/15` once those run out, and `2001:db8::/32` for IPv6), so the
  same address always gets the same replacement and different addresses get
  different ones;
- each port from 1024 up with another port from 1024 up;
- each container name with `vpn-<n>` if the container has its own network
  namespace with a tunnel interface in it, or `app-<n>` otherwise, and each
  container ID with a made-up one;
- each user-defined network name with `network-<n>`;
- each interface name with a generic one, except common names such as `lo`,
  `eth0`, `docker0` and `tun0`;
- each proxy host name with the container's new name, or `host-<n>`.

It keeps private, loopback, link-local, multicast, carrier-grade NAT
(`100.64.0.0/10`) and reserved addresses, ports below 1024, PIDs,
connection states and traffic counters as they are. Wayout
refuses to sanitise a snapshot with a Docker network on a public subnet.
Read a sanitised snapshot before you share it. Its folders are created with
mode `0755` and its files with `0644`, so it can be read over a network
share.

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
