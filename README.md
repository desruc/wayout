# Wayout

> **Pre-release.** Wayout is under active development. It records what it
> sees, but its page shows only the routes out of the server, where each
> container's traffic goes and one row per container so far. Expect breaking
> changes until v0.1.

See [What Wayout touches](docs/what-wayout-touches.md) for everything it
reads, calls, sends or writes outside its own process.

Wayout shows, for each Docker container on a server, how its traffic leaves
(directly, through a VPN, or through a proxy), which public IP it appears as,
and where it connects, over time.

It is built for security-minded self-hosters, starting with Unraid.

## Running

Wayout runs as one container on the server it watches. The image is
`desruc/wayout`, for `linux/amd64` only, and the `edge` tag follows `main`.
It needs Docker 25 or later.

```sh
docker run -d --name wayout --restart unless-stopped \
  --net=host --pid=host --cap-drop=ALL --read-only \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v wayout-data:/data \
  desruc/wayout:edge
```

- `--pid=host` lets Wayout read each container's connection table and
  interface counters under `/proc`. Without it, Wayout refuses to start.
- `--net=host` lets it reach a proxy on any Docker network to probe it.
- It runs as root, the image's default user, because the kernel lets only
  root read a connection table, and the Docker socket is normally open only
  to root and the `docker` group. `--cap-drop=ALL` takes away every
  capability root would have, and Wayout needs none of them.
- `--read-only` makes the root filesystem read-only. Wayout writes only to
  `/data`.
- The Docker socket is how Wayout lists and inspects containers. It sends
  only `GET` requests.
- `/data` holds the SQLite database. Keep it on a local disk, not a network
  share.

Access to the Docker socket is equivalent to root on the host, and mounting
it with `:ro` doesn't stop a program from sending any request through it,
writes included. To limit what Wayout can ask Docker for, put a filtering
socket proxy in front of the socket, set `DOCKER_HOST` to the proxy's
address and leave out the socket mount. [What Wayout
touches](docs/what-wayout-touches.md#docker-api-endpoints) lists what the
proxy needs to allow.

Once it's running, open `http://<server>:3020/` for the page, and
`http://<server>:3020/healthz` answers `{"status":"ok"}`. There's no login,
so keep the port on your LAN, and put a reverse proxy that adds one in front
of it before you expose it further.
[What Wayout touches](docs/what-wayout-touches.md#listening-port) lists what
the port serves.

### Settings

Wayout is configured by environment variables only, set with `-e` on
`docker run`. It refuses to start if a value is invalid or a `WAYOUT_`
variable is unknown.

| Variable | Default | What it does |
| --- | --- | --- |
| `WAYOUT_LISTEN` | `:3020` | Address and port to serve the page and API on. `:3020` is every address on port 3020. |
| `WAYOUT_DATA_DIR` | `/data` | Folder for the database. It must already exist. |
| `WAYOUT_PROC_ROOT` | `/proc` | The host's `/proc`, as Wayout sees it. |
| `DOCKER_HOST` | `unix:///var/run/docker.sock` | Docker API address, `unix://` or `tcp://`. |
| `WAYOUT_RETENTION` | `30d` | How long to keep recorded data, in whole days. |
| `WAYOUT_PROXY_PROBE` | `true` | Probe endpoints that containers connect to, to see whether they are proxies. |
| `WAYOUT_EXIT_IP_CHECK` | `true` | Ask IP-echo providers which public IP each route appears as. |
| `WAYOUT_IP_PROVIDERS_DIRECT` | Three providers | Comma-separated URLs asked directly from the server. |
| `WAYOUT_IP_PROVIDERS_TUNNEL` | Three other providers | Comma-separated URLs asked through a proxy. |
| `WAYOUT_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. Only `debug` logs IP addresses. |

Probes and exit-IP checks are the only requests Wayout sends outside the
server. [What Wayout touches](docs/what-wayout-touches.md#outbound-requests)
lists the default providers and what each request reveals.

### Network owners

The page names the network that owns each public destination, with its AS
number, from DB-IP's free IP to ASN Lite database. The database is
downloaded when the image is built and read from the image, so Wayout never
looks a destination up over the network. [What Wayout
touches](docs/what-wayout-touches.md#network-owners) says where it comes
from. Running Wayout outside the image, such as with `go run`, works the
same without the names.

### Seeing what it sees

To print what Wayout sees right now, run `wayout dump` in the container:

```sh
docker exec wayout /wayout dump
```

It prints, as JSON, the containers, each one's route, the destinations in
one fresh sample and the latest exit IPs that `wayout run` stored. The routes
come from that sample alone, so a container that isn't using its proxy at
that moment shows as direct, while the page keeps showing it as using the
proxy for [24 hours after it last did](docs/what-wayout-touches.md#what-is-recorded-and-what-is-not).
It uses
the running container's settings, probes again unless
`WAYOUT_PROXY_PROBE=false`, and never changes the database. The output
contains IP addresses, so treat it like the database.

`docker stop wayout` saves the unfinished minute before Wayout exits.

## Licence

[MIT](LICENSE)

The Docker image also contains [IP to ASN Lite](https://db-ip.com/db/download/ip-to-asn-lite)
by [DB-IP](https://db-ip.com), licensed under
[CC BY 4.0](https://creativecommons.org/licenses/by/4.0/).
