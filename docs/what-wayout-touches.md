# What Wayout touches

Everything Wayout reads, calls, sends, serves or writes outside its own
process is listed here. Every change that adds something to this list updates this page in the
same pull request.

## Files read

Wayout can read these files for a process, under `WAYOUT_PROC_ROOT`
(default `/proc`). Each one describes the network namespace the process is
in. PID 1 gives the host's namespace, and a container's main process gives
that container's.

- `<pid>/net/nf_conntrack`: the namespace's connection-tracking table, to see
  which connections leave it and where they go. Wayout keeps IPv4 TCP, UDP
  and ICMP entries and skips the rest.
- `<pid>/net/dev`: byte and packet counters for each network interface in the
  namespace, to measure traffic and spot tunnel interfaces.

When each command reads them:

- `wayout run`, every 10 seconds: `nf_conntrack` for PID 1 and both files
  for the main process of each running container that has its own network
  namespace. A container that uses the host's network or shares another
  container's namespace isn't read separately. Every 60 seconds, when it
  refreshes the list of containers, it reads `dev` for each of those
  containers again, for the interface names. At startup it checks that PID
  1's `nf_conntrack` exists, and refuses to start if it doesn't, because
  without it Wayout would see no connections at all.
- `wayout dump`: the same files, once.
- `wayout snapshot`: both files, for PID 1 and the main process of every
  running container, once.

A container whose files are gone when Wayout reads them has stopped, and is
skipped with a warning until the next refresh. If that happens to every
running container that has its own namespace or shares one when
`wayout run` or `wayout dump` starts, they refuse to start: Wayout is
probably not running with `--pid=host`, and would see only the host. They
check this before opening the database, so a run without `--pid=host`
leaves `WAYOUT_DATA_DIR` as it was.

`wayout run` also reads `/usr/share/wayout/dbip-asn-lite.csv.gz` once, at
startup: the [network-owner database](#network-owners) built into the image.
Without it, as when Wayout runs outside the image, it logs that destinations
show without network owners and carries on. If the file is there but can't be
read, `wayout run` refuses to start.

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

`wayout run` lists the containers and inspects each one every 60 seconds,
then inspects each running container once more to check that its main
process didn't change while Wayout read its files. That's one list and
about two inspects per container a minute. `wayout dump` does the same once.
Only `wayout snapshot` lists networks.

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

## Listening port

`wayout run` serves HTTP on `WAYOUT_LISTEN`, which defaults to `:3020`:
port 3020 on every address of the server, since Wayout runs with
`--net=host`. To serve on one address only, set it to that address and
port, such as `127.0.0.1:3020` for a reverse proxy on the same server. No
other command listens. If the port is taken, `wayout run` exits with an
error before it starts collecting.

There's no login. Anyone who can reach the port can read everything served
here, so keep it on your LAN, and put a reverse proxy that adds a login in
front of it before you expose it any further.

| Path | What it answers |
| --- | --- |
| `GET /` | The page, and the HTML, CSS and JavaScript files it loads, along with Apache ECharts and its licences under `/vendor/echarts/`. They're built into the binary and are the same for every server. |
| `GET /healthz` | `{"status":"ok"}` while `wayout run` is running. Nothing about the server or its containers. |
| `GET /api/summary` | Each route out of the server: direct, and each VPN container by name with the address and port of each proxy in it and what its probe found (a proxy, a proxy that needs a password, a proxy whose check failed, or a possible proxy that wasn't verified) and when a container last used it. For each route, the latest exit IP found and when, or whether its check failed, hasn't happened yet, isn't possible (a VPN container without a verified proxy) or is turned off. Also the time of the last recorded minute and the database's size in bytes. |
| `GET /api/containers` | For the range in `since` (`1h`, `24h`, `7d` or `30d`, and `24h` without it): each container seen in it by name, when it was last seen, its latest route (with the proxy's container, address and port and when the container last used it, the container whose network it shares, or that it's on the host's network, so its connections are listed under the host), how many different public destinations (address, port and protocol) it connected to directly while its route went through a proxy, and its 5 destinations with the most connection-minutes, where a connection open for an hour counts 60 (address, port, protocol, that count, and for a public address the [network that owns it](#network-owners), by name and AS number). The host's top destinations are listed separately, as the host. |
| `GET /api/containers/{name}/traffic` | For the range in `since`, the bytes the container's network namespace received and sent, added up in buckets of 1 minute (`1h`), 15 minutes (`24h`), 1 hour (`7d`) or 6 hours (`30d`), and for a VPN container the bytes through its tunnel separately. A bucket with nothing recorded has no byte counts. `404` for a name Wayout hasn't recorded, and for the host. |
| `GET /api/flows` | For the range in `since`, each container seen in it with its latest route (as in `/api/containers`), and its 10 destinations with the most connection-minutes (plus its proxy, if it uses one that isn't among them), with how many other destinations it had and their connection-minutes added up. Each destination has its network owner, as in `/api/containers`. The host's are listed separately, as the host. A VPN container's destinations are only those outside its tunnel, such as the tunnel's own connection to the VPN server, and a container using a proxy shows the proxy as its destination, because Wayout never records what goes through either. |

These answers include container names, the Docker addresses of proxies,
exit IPs and the public addresses containers connect to, which is what the
page shows. They never include anything Wayout doesn't store, such as
environment variables.

The page loads everything from Wayout itself: no fonts, scripts, images or
anything else from another server, and no analytics. Its only links to
another site are the credit for the network-owner database at the bottom, to
`https://db-ip.com` and to the CC BY 4.0 licence on
`https://creativecommons.org`. They're plain links: the browser contacts
those sites only if you click one, and the page's `Referrer-Policy:
no-referrer` stops the browser telling them which page, and so which server
address, you came from. Its files are sent with
the content security policy `default-src 'self'; img-src 'self' data:`, so
the browser refuses to load a file from any other address, or to let the
page's scripts fetch from one, even if a later change tried to. While it's
open in a visible tab, the page asks `/api/summary` for the latest picture
once a minute, along with `/api/flows` and `/api/containers` for the chosen
range and `/api/containers/{name}/traffic` for each container with its own
network.
A container on the host's network or another container's has no traffic
of its own to ask for.

A `since` other than `1h`, `24h`, `7d` or `30d` answers `400`. Every other
path answers `404`. Only `GET` and `HEAD` are answered; any other method
gets `405`, so nothing can be changed through the port.
Wayout doesn't log requests or the addresses they come from.

A client has 5 seconds to send a request's headers, and a connection left
idle is closed after 60 seconds. When `wayout run` is stopped with
`SIGTERM` or `SIGINT`, it stops accepting connections and gives requests
already running up to 5 seconds to finish before closing them, while the
collector writes the unfinished minute. Both finish within Docker's default
10-second stop timeout.

## Outbound requests

For each request: who it goes to, how often, and what it reveals.

Wayout asks IP-echo providers which IP address a request arrives from. It
keeps two separate lists of them: tunnel providers, asked only through a
proxy, and direct providers, asked only from the server itself. A provider in
both lists could link the server's real IP to the IP of the VPN behind its
proxy, so when exit-IP checks are on, Wayout refuses to start if one list
has the same host name as the other, or a subdomain of it, such as
`icanhazip.com` and `ipv4.icanhazip.com`. It can't tell when two otherwise
unrelated host names are run by the same company, so the defaults below share
none.

Any `http://` or `https://` URL that answers with just an IP address works,
and setting a variable replaces its whole list.

### Tunnel providers

`WAYOUT_IP_PROVIDERS_TUNNEL` defaults to:

| Provider | URL | Run by |
| --- | --- | --- |
| icanhazip | `https://ipv4.icanhazip.com/` | Cloudflare |
| AWS checkip | `https://checkip.amazonaws.com/` | Amazon Web Services |
| ipinfo | `https://ipinfo.io/ip` | IPinfo, hosted by Google |

They are asked by [probes](#probes) and by
[exit-IP checks](#exit-ip-checks) of a proxy route. The request goes through
the proxy, never directly.

- **What the provider learns:** the proxy's exit IP, and when something
  behind it checked.
- **What the proxy learns:** over `https://`, only the provider's name and
  port. Over `http://`, it sees the whole request and answer and could change
  the answer, so `https://` providers are the safer choice.
- Wayout doesn't look up the provider's name in DNS. The proxy does.
- Each default host name has IPv4 addresses only. Wayout can't tell the
  proxy which to use, so a host with both could answer with the VPN's IPv6
  address while the others answer with its IPv4 one, and they wouldn't
  agree.

### Direct providers

`WAYOUT_IP_PROVIDERS_DIRECT` defaults to:

| Provider | URL | Run by | What it says about logging |
| --- | --- | --- | --- |
| Mullvad | `https://am.i.mullvad.net/ip` | Mullvad VPN AB, hosted by 31173 Services AB in Sweden | Its [no-logging policy](https://mullvad.net/help/no-logging-data-policy/) says its nginx access logs don't contain IPs and are kept for up to 5 minutes. The policy doesn't name this host. |
| ident.me | `https://v4.ident.me/` | Not stated, hosted by Hetzner in Germany | Nothing published. |
| SeeIP | `https://ipv4.seeip.org/` | UNVIO, LLC | "No user information is ever logged no matter what." ([seeip.org](https://seeip.org/)) |

They are asked only by the [exit-IP check](#exit-ip-checks) of the direct
route, straight from the server.

- **What the provider learns:** the server's real IP, and when it checked.
- Wayout looks up the provider's name using the server's DNS resolver.
- The request is sent over IPv4 only, whatever the provider supports. On a
  server with both IPv4 and IPv6, providers would otherwise answer with
  different addresses and never agree.

### Every IP-echo request

- **What is sent:** an HTTP/1.1 `GET` with `Host`,
  `User-Agent: curl/8.7.1` and `Accept: */*`, and no other headers, cookies
  or body. A provider URL with `user:password@` also sends that username and
  password in an `Authorization: Basic` header, which over `http://` a
  proxy can read. Redirects are not followed. The TLS handshake is Go's, not
  curl's, so a provider that fingerprints handshakes can tell the two apart.
- Each request gets 10 seconds, of which 5 to connect.
- `HTTP_PROXY`, `HTTPS_PROXY`, `ALL_PROXY` and `NO_PROXY` in Wayout's own
  environment are ignored.

## Exit-IP checks

`wayout run` checks each route out of the server, not each container: the
server itself, directly, and each proxy a container uses, through that
proxy, once a probe has got an exit IP back through it. A VPN container
without a proxy isn't checked, and neither is a proxy that needs a password
or whose check failed. `wayout dump` never runs a check; it shows the latest
results `wayout run` stored.

Wayout works out the routes again every minute, from the connections it has
seen in the last 15 minutes, so a proxy whose clients connect every few
minutes stays on the list between their connections. A container keeps
[showing as using its proxy](#what-is-recorded-and-what-is-not) for longer
than that, but a proxy no container has used for 15 minutes isn't checked:
the page shows its last exit IP and when it was found, and checks start again
once a container uses it.

A check asks the providers in its list one at a time, in random order, and
stops as soon as more than half of the list agree on an address (two of the
default three). Otherwise it asks every provider in the list. The result is
one of:

- **Exit IP found:** more than half of the list gave the same address.
- **No majority:** enough providers answered, but too few of them agree.
- **Failed:** too few providers answered to make a majority, such as one of
  three. The provider or the VPN may be down.

Wayout never logs the exit IP it finds. It logs a warning, without
addresses, when a check finds no majority or fails.

- **How often:** each proxy route every 8 to 12 minutes, and the direct
  route every 25 to 35 minutes, each wait picked at random. Checks run one
  at a time, with at least a minute between the end of one and the start of
  the next, so a direct check and a proxy check never happen at the same
  moment. A new route is checked as soon as that gap allows, usually within
  two minutes of appearing. A route that drops off the list and comes back
  before its next check is due keeps that time, so it isn't checked early.
  At startup, Wayout picks each route's next check from the last check
  stored in the database, so restarting Wayout doesn't check any route
  early either.
- **How many requests:** two or three per check with the default lists.

With `WAYOUT_EXIT_IP_CHECK=false`, the checker sends nothing at all.
`WAYOUT_PROXY_PROBE` controls probes separately.

## Probes

Wayout probes only endpoints (an IP address and port) that other containers
already connect to: a TCP port on a VPN container's own Docker address, seen
in that container's connection table as a connection from another
container. It never probes a destination outside the server, or an endpoint
no container uses.

`wayout run` probes each endpoint that a container has connected to in the
last 15 minutes, one probe at a time. `wayout dump` probes each endpoint it
sees in its one reading, so each run of it probes again. Its routes come from
that reading alone, without the proxies `wayout run` remembers.

A probe asks the endpoint to fetch the URL of one
[tunnel provider](#tunnel-providers), picked at random, first as an HTTP
proxy and then as a SOCKS5 proxy, and stops at the first protocol the
endpoint answers as. It sends at most one request to the provider per
protocol, usually one in all.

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
  (proxies differ in which of these they send when they can't reach the
  destination; tinyproxy sends `500`), and an
  `https://` provider that answers through the tunnel with something other
  than an IP address, such as an error or a redirect. It also covers an HTTP
  proxy that accepts `CONNECT` but then fails or runs out of time. A `200`
  that describes a body, as a web page does, doesn't count as accepting it.
- **Not a proxy:** anything else, such as a refused connection or a
  `CONNECT` answered with any other status.
- **Not verified:** the endpoint accepted the connection but didn't answer
  the HTTP attempt in time or answer as a SOCKS5 proxy, or probing is off. It
  may be a slow proxy, so it shows as a possible proxy.

A web server that answers `CONNECT` with `500` or `503` shows as a proxy
whose check failed. With an `http://` provider, only `407` counts as a sign
of a proxy, because any other reply could come from the endpoint itself.

Each attempt gets 10 seconds, of which 5 to connect. A port that isn't a
proxy, such as a web UI, usually holds the SOCKS5 attempt for the full 10
seconds. Each endpoint's result, proxy or not, is kept for five minutes before
the endpoint is probed again, or one minute if it wasn't verified.

With `WAYOUT_PROXY_PROBE=false`, Wayout connects to neither the endpoint nor
any provider, and the result is "not verified", meaning the endpoint may be a
proxy.

## Network owners

The page names the network that owns each public destination, such as an
ISP, a hosting company or a CDN, with its AS number. Wayout looks this up in
DB-IP's free [IP to ASN Lite](https://db-ip.com/db/download/ip-to-asn-lite)
database, which is built into the Docker image, and never over the network:
no lookups, no reverse DNS, and no request to DB-IP or anyone else while it
runs. Reverse DNS is left out on purpose, because it would send each
destination to the DNS resolver.

- **When it's fetched:** once, when the image is built, by the machine
  building it: GitHub's for the published image, or yours if you build the
  image yourself. It comes from
  `https://download.db-ip.com/free/dbip-asn-lite-<year>-<month>.csv.gz`.
  DB-IP publishes a new file at the start of each month. The build takes the
  current month's, or last month's if this month's isn't out yet, and fails
  rather than build an image with a missing, cut-short or unreadable file. A
  build of your own reuses Docker's cached download until you clear the
  build cache or build with `--no-cache`.
- **What DB-IP learns:** the public IP address of the machine building the
  image, that it downloaded the file with `curl`, and when. For the published
  image that's GitHub's, so DB-IP learns nothing about you or the server
  Wayout runs on. If you build the image yourself, it's your own
  connection's address.
- **What's in the image:** the file as downloaded, at
  `/usr/share/wayout/dbip-asn-lite.csv.gz`, and
  `/usr/share/wayout/dbip-asn-lite-source.txt` with the month of the release,
  the address it came from, when, and its SHA-256. The image isn't rebuilt
  each month, so the names are as of the image's build. Read the file with
  `docker cp wayout:/usr/share/wayout/dbip-asn-lite-source.txt -`, which
  prints it inside a tar archive.
- Wayout uses its IPv4 ranges only. Private, loopback, carrier-grade NAT and
  other non-public addresses never get an owner, even if the file lists one.
  Documentation addresses aren't in the file, so they don't either.
- Loading it at startup takes about a quarter of a second, and Wayout uses
  about 25 MB more memory with it than without.

The database is licensed under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/),
which asks for credit, so the page links to DB-IP at the bottom.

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
be a folder that already exists, mounted from the host. `wayout run` opens
it once it has checked that it can read the host's and the containers'
files under `WAYOUT_PROC_ROOT`, and Wayout writes these files there, all
with mode `0600`:

- `wayout.db`: the SQLite database, created if it doesn't exist.
- `wayout.db-wal` and `wayout.db-shm`: SQLite's write-ahead log and its
  index. They exist while the database is open, and SQLite removes them when
  it is closed cleanly. If Wayout stops without closing it, they stay, and
  SQLite replays the log the next time Wayout opens the database.

`wayout run` also opens the database a second time, read-only, for the API,
so a slow request never holds up the minute's write. `wayout dump` opens the
database read-only too, and only if `wayout run` has already created it. It never changes the database, but if `wayout run`
isn't running, SQLite creates an empty `wayout.db-wal` and a
`wayout.db-shm` to read it, and leaves them for `wayout run` to use.

SQLite writes nothing else, not even temporary files: sorts and temporary
tables are kept in memory, so the database works on a read-only root
filesystem. Keep the folder on a local disk, because SQLite's write-ahead log
doesn't work over a network filesystem.

`wayout run` writes to the database once a minute, just after the minute
ends, and after each exit-IP check. When it's stopped with `SIGTERM` or
`SIGINT`, it writes the unfinished minute before closing the database, so
if Wayout starts again within the same minute, a connection open across the
restart counts twice in that minute. At
startup and then once a day, it deletes everything older than
`WAYOUT_RETENTION` (default 30 days). A day's destination totals are
deleted as soon as any part of that day is older, and the rest of that day's
total is worked out again from the rows still kept. `wayout dump` only reads the latest
exit-IP checks.

`wayout dump` prints what it read to standard output as JSON, including
container, proxy, destination and exit IP addresses. Its logs leave
addresses out, as `wayout run`'s do.

## What is recorded, and what is not

`wayout run` reads the connection table of the host (PID 1) and of each
container's network namespace, and keeps only these:

- For an ordinary container, the connections it starts from its own
  addresses, from its namespace's table. A namespace that isn't tracking
  connections has an empty table, which is the case for containers on
  Docker's default bridge network. For those, the connections come from the
  host's table instead, where the host sees them under the container's
  address. Connections into a container, such as a LAN client opening its
  web interface, aren't kept.
- For a VPN container (one with a `tun*` or `wg*` interface in its
  namespace), the connections it starts from its own Docker address outside
  the tunnel, including the tunnel's own connection to the VPN server, and
  connections into it from other containers, such as a container using its
  proxy.
- For the host, the connections to public addresses that the host neither
  NATs nor forwards to a container. A container that uses the host's network
  counts as the host. Wayout doesn't know the host's own addresses yet, so
  it can't tell the host's connections to private addresses apart from
  connections into the host, and keeps neither. On a host with a public
  address, such as a VPS, that also means connections from the internet into
  a service running on the host itself are kept, as if the host had started
  them, with the visitor's address.

Nothing that goes through a tunnel is kept, in either direction: not the
addresses a VPN container, or a container sharing its namespace, connects
to through the tunnel, and not the peers that connect in through it, such as
through a forwarded port. A connection the namespace rewrites onto the
tunnel's address is dropped too. The host's table is used for a container
only when the container's own table is empty: a container that takes traffic
out of a tunnel and passes it on, such as a WireGuard server's, tracks that
traffic in its own namespace, and the host would see it under the
container's address.

Of the connections it keeps, Wayout stores one row per container,
minute and destination: the destination's address, port and protocol, and
how many connections to it were open during that minute. A connection open
for an hour counts once in each of its 60 minutes. Source addresses and
ports aren't stored, and neither are bytes per destination. A connection
from a container into a VPN container, such as one using its proxy, is
stored as that container's connection to the VPN container's address and
port. The host's connections are stored under the name `(host)`, which
Docker doesn't allow as a container name.

Wayout also adds each of these rows to a total for its container,
destination and day (in UTC): the connection-minutes, and how many of them
came while the container's route went through a proxy. These totals hold
nothing the rows don't, and let the page add up 30 days without reading
every minute. Upgrading from a version without them works them out from the
stored rows once, when `wayout run` first opens the database, which takes
about two minutes for 30 days of a busy server. Until it finishes, Wayout
records nothing, doesn't serve the page or `/healthz`, and logs that it's
upgrading the database. Stopping it then is safe: the database stays as it
was, and the upgrade starts again at the next start.

For traffic, Wayout stores the bytes each container's network namespace
received and sent in each minute, from the counters of its interfaces
other than `lo`. Bytes through `tun*` and `wg*` interfaces are stored
separately, as the tunnel's volume, without anything about what went
through it. The host's own traffic isn't stored. A container that shares
another container's namespace has no rows of its own, because its
connections and traffic are the other container's.

For routes, Wayout stores each running container's route every minute:
direct, VPN, proxy or possible proxy with the proxy's address and port and
the name of the container the proxy is in, or the name of the container
whose namespace it shares. A container on the host's network is stored as
sharing the namespace of `(host)`. For a proxy, it also stores what the
probe found: a proxy, a proxy that needs a password, or a proxy whose check
failed.

The route comes from the connections seen in the last 15 minutes and, for a
container that used a proxy before that, from the minutes already stored:

- Once a probe has got an exit IP back through a proxy a container uses, the
  container's route stays that proxy for 24 hours after it last used it.
  Those minutes are stored without a probe result, because an idle proxy
  isn't probed. If you turn a container's proxy off, it can take up to a day
  to show as direct.
- Its public connections outside the proxy during that time count as
  bypasses. Those from before Wayout first saw it use the proxy don't,
  because nothing showed then that it had one.
- A possible proxy, a proxy that needs a password and a proxy whose check
  failed aren't remembered on their own. They show only while the container
  has used them in the last 15 minutes.
- What the container does now comes first: using another proxy that a probe
  found, sharing a VPN container's network or using the host's. The proxy is
  also dropped while its container isn't running, has no tunnel or no longer
  has that address, and when a probe says the endpoint isn't a proxy.

If Wayout starts again within the same minute, it keeps the route it stored
for that minute before it stopped, which saw more of those connections.

For each exit-IP check, Wayout stores when it ran, whether it was direct or
through a proxy (with the proxy's address and port), and the exit IP it
found, if any.
