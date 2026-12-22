import assert from "node:assert/strict";
import { test } from "node:test";
import { flowDiagram } from "./flows.js";

const proxyEndpoint = "172.18.0.3:1050";

function flows(containers, hostDestinations = []) {
  return {
    from: "2026-12-20T06:00:00Z",
    to: "2026-12-20T07:00:00Z",
    host: { destinations: hostDestinations, other_destinations: none() },
    containers,
  };
}

function container(name, route, destinations, otherDestinations = none()) {
  return { name, route, destinations, other_destinations: otherDestinations };
}

function destination(address, connectionMinutes, protocol = "tcp") {
  return { protocol, destination: address, connection_minutes: connectionMinutes };
}

function none() {
  return { destinations: 0, connection_minutes: 0 };
}

function linksBetween(diagram, source, target) {
  return diagram.links.filter((link) => link.source === source && link.target === target);
}

test("a proxy client reaches its VPN only through the proxy endpoint, and everything else is drawn as direct", () => {
  const diagram = flowDiagram(flows([
    container("vpn-1", { kind: "vpn" }, [destination("192.0.2.50:51820", 60, "udp")]),
    container("app-1", { kind: "proxy", proxy: { container: "vpn-1", endpoint: proxyEndpoint } }, [
      destination(proxyEndpoint, 40),
      destination("198.51.100.7:443", 5),
    ], { destinations: 3, connection_minutes: 2 }),
  ]));

  assert.deepEqual(
    linksBetween(diagram, "container:app-1", "way-out:vpn:vpn-1").map((link) => [link.role, link.value]),
    [["vpn", 40]],
  );
  assert.deepEqual(
    linksBetween(diagram, "container:app-1", "way-out:direct").map((link) => [link.role, link.value]),
    [["not-through-proxy", 7]],
  );
  assert.equal(diagram.nodes.some((node) => node.id === `destination:tcp/${proxyEndpoint}`), false);
  assert.deepEqual(
    diagram.links.filter((link) => link.source === "way-out:vpn:vpn-1").map((link) => [link.target, link.value]),
    [["destination:udp/192.0.2.50:51820", 60]],
  );
  assert.deepEqual(
    linksBetween(diagram, "way-out:direct", "destination:tcp/198.51.100.7:443").map((link) => link.role),
    ["not-through-proxy"],
  );
});

test("a proxy client that made no connection to its proxy in the range has no flow into the VPN", () => {
  const diagram = flowDiagram(flows([
    container("app-1", { kind: "proxy", proxy: { container: "vpn-1", endpoint: proxyEndpoint, last_used_at: "2026-12-20T01:00:00Z" } }, [
      destination("198.51.100.7:443", 5),
    ]),
  ]));

  assert.deepEqual(
    diagram.links.map((link) => [link.source, link.target, link.role]),
    [
      ["container:app-1", "way-out:direct", "not-through-proxy"],
      ["way-out:direct", "destination:tcp/198.51.100.7:443", "not-through-proxy"],
    ],
  );
  assert.match(diagram.nodes[0].details[1].text, /last used 6 h ago$/);
});

test("an unverified proxy is drawn as a possible proxy", () => {
  const diagram = flowDiagram(flows([
    container("app-1", { kind: "possible_proxy", proxy: { container: "vpn-1", endpoint: proxyEndpoint } }, [destination(proxyEndpoint, 4)]),
  ]));

  assert.deepEqual(diagram.links.map((link) => [link.source, link.target, link.role]), [["container:app-1", "way-out:vpn:vpn-1", "possible-proxy"]]);
});

test("the host is this server, and containers on its network or sharing another's are counted under them", () => {
  const diagram = flowDiagram(flows([
    container("app-1", { kind: "host_network" }, []),
    container("vpn-1", { kind: "vpn" }, [destination("192.0.2.50:51820", 6, "udp")]),
    container("app-2", { kind: "shared_namespace", namespace_container: "vpn-1" }, []),
    container("app-3", { kind: "direct" }, []),
  ], [destination("192.0.2.1:443", 3)]));

  assert.deepEqual(diagram.nodes.filter((node) => node.depth === 0).map((node) => node.name), ["This server", "vpn-1"]);
  assert.equal(JSON.stringify(diagram).includes("(host)"), false);
  assert.deepEqual(diagram.memberships, {
    hostNetwork: ["app-1"],
    sharedNamespace: [{ name: "app-2", owner: "vpn-1" }],
    quiet: ["app-3"],
  });
});

test("destinations past the cap for a way out are added up without losing any connection-minutes", () => {
  const destinations = Array.from({ length: 14 }, (_, index) => destination(`198.51.100.${index + 1}:443`, index + 1));
  const diagram = flowDiagram(flows([container("app-1", { kind: "direct" }, destinations, { destinations: 4, connection_minutes: 9 })]));

  const intoDirect = diagram.links.filter((link) => link.target === "way-out:direct").reduce((sum, link) => sum + link.value, 0);
  const outOfDirect = diagram.links.filter((link) => link.source === "way-out:direct").reduce((sum, link) => sum + link.value, 0);
  assert.equal(intoDirect, 105 + 9);
  assert.equal(outOfDirect, intoDirect);
  assert.equal(diagram.nodes.filter((node) => node.depth === 2).length, 11);
});

test("a destination with a network owner names it under the address and in the tooltip", () => {
  const owned = { ...destination("192.0.2.1:443", 3), network_owner: { as_number: 64497, name: "owner-2" } };
  const diagram = flowDiagram(flows([container("app-1", { kind: "direct" }, [owned, destination("203.0.113.9:443", 1)])]));

  const ownedNode = diagram.nodes.find((node) => node.id === "destination:tcp/192.0.2.1:443");
  assert.equal(ownedNode.name, "192.0.2.1:443\nowner-2");
  assert.deepEqual(ownedNode.details[1], { style: "note", text: "owner-2 · AS64497" });
  assert.equal(diagram.nodes.find((node) => node.id === "destination:tcp/203.0.113.9:443").name, "203.0.113.9:443");
});
