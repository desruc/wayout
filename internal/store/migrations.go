package store

var migrations = []string{
	schemaVersion1,
	schemaVersion2,
	schemaVersion3,
}

const schemaVersion1 = `
CREATE TABLE containers (
	id   INTEGER PRIMARY KEY,
	name TEXT NOT NULL UNIQUE
) STRICT;

CREATE TABLE route_snapshots (
	container_id           INTEGER NOT NULL REFERENCES containers (id),
	observed_at            INTEGER NOT NULL,
	kind                   TEXT NOT NULL CHECK (kind IN ('direct', 'vpn', 'shared_namespace', 'proxy', 'possible_proxy')),
	namespace_container_id INTEGER REFERENCES containers (id),
	proxy_address          TEXT,
	CHECK ((kind = 'shared_namespace') = (namespace_container_id IS NOT NULL)),
	CHECK ((kind IN ('proxy', 'possible_proxy')) = (proxy_address IS NOT NULL)),
	PRIMARY KEY (container_id, observed_at)
) STRICT, WITHOUT ROWID;

CREATE TABLE traffic_minute (
	container_id             INTEGER NOT NULL REFERENCES containers (id),
	minute                   INTEGER NOT NULL CHECK (minute % 60 = 0),
	received_bytes           INTEGER NOT NULL,
	transmitted_bytes        INTEGER NOT NULL,
	tunnel_received_bytes    INTEGER,
	tunnel_transmitted_bytes INTEGER,
	CHECK ((tunnel_received_bytes IS NULL) = (tunnel_transmitted_bytes IS NULL)),
	PRIMARY KEY (container_id, minute)
) STRICT, WITHOUT ROWID;

CREATE TABLE connections_minute (
	container_id        INTEGER NOT NULL REFERENCES containers (id),
	minute              INTEGER NOT NULL CHECK (minute % 60 = 0),
	protocol            TEXT NOT NULL CHECK (protocol IN ('tcp', 'udp', 'icmp')),
	destination_address TEXT NOT NULL,
	destination_port    INTEGER NOT NULL,
	connection_count    INTEGER NOT NULL CHECK (connection_count > 0),
	bytes               INTEGER,
	CHECK (CASE protocol WHEN 'icmp' THEN destination_port = 0 ELSE destination_port BETWEEN 1 AND 65535 END),
	PRIMARY KEY (container_id, minute, protocol, destination_address, destination_port)
) STRICT, WITHOUT ROWID;

CREATE TABLE exit_ip_checks (
	checked_at       INTEGER NOT NULL,
	route_kind       TEXT NOT NULL CHECK (route_kind IN ('direct', 'vpn', 'proxy')),
	vpn_container_id INTEGER REFERENCES containers (id),
	proxy_address    TEXT,
	exit_address     TEXT,
	CHECK ((route_kind = 'vpn') = (vpn_container_id IS NOT NULL)),
	CHECK ((route_kind = 'proxy') = (proxy_address IS NOT NULL))
) STRICT;
`

const schemaVersion2 = `
ALTER TABLE route_snapshots ADD COLUMN proxy_container_id INTEGER REFERENCES containers (id) CHECK (proxy_container_id IS NULL OR proxy_address IS NOT NULL);
ALTER TABLE route_snapshots ADD COLUMN proxy_verdict TEXT CHECK (proxy_verdict IS NULL OR (kind = 'proxy' AND proxy_verdict IN ('proxy', 'proxy_needs_password', 'proxy_check_failed')));
`

const schemaVersion3 = `
CREATE TABLE connections_day (
	container_id               INTEGER NOT NULL REFERENCES containers (id),
	protocol                   TEXT NOT NULL CHECK (protocol IN ('tcp', 'udp', 'icmp')),
	destination_address        TEXT NOT NULL,
	destination_port           INTEGER NOT NULL,
	day                        INTEGER NOT NULL CHECK (day % 86400 = 0),
	connection_minutes         INTEGER NOT NULL CHECK (connection_minutes > 0),
	proxied_connection_minutes INTEGER NOT NULL CHECK (proxied_connection_minutes BETWEEN 0 AND connection_minutes),
	PRIMARY KEY (container_id, protocol, destination_address, destination_port, day)
) STRICT, WITHOUT ROWID;
` + dayTotalsFromMinutes +
	// An INSERT from a SELECT with a join needs a WHERE clause before ON
	// CONFLICT: https://sqlite.org/lang_upsert.html#parsing_ambiguity
	`
WHERE true` + dayTotalsUpsert
