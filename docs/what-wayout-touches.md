# What Wayout touches

Everything Wayout reads, calls, sends or writes outside its own process is
listed here. Every change that adds something to this list updates this page in the
same pull request.

## Files read

Wayout can read these files for a process, under `WAYOUT_PROC_ROOT`
(default `/proc`). Each one describes the network namespace the process is
in. PID 1 gives the host's namespace, and a container's main process gives
that container's. Nothing calls these reads yet, so a running Wayout doesn't
open them.

- `<pid>/net/nf_conntrack`: the namespace's connection-tracking table, to see
  which connections leave it and where they go. Wayout keeps IPv4 TCP, UDP
  and ICMP entries and skips the rest.
- `<pid>/net/dev`: byte and packet counters for each network interface in the
  namespace, to measure traffic and spot tunnel interfaces.

## Docker API endpoints

Nothing yet.

## Outbound requests

For each request: who it goes to, how often, and what it reveals.

Nothing yet.

## Probes

Nothing yet.

## Files written

Nothing yet.

## What is not recorded

Wayout doesn't record anything yet.
