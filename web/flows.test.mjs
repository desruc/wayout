import assert from "node:assert/strict";
import { test } from "node:test";

class FakeNode {}

class FakeElement extends FakeNode {
  children = [];
  className = "";

  constructor(tagName) {
    super();
    this.tagName = tagName.toUpperCase();
  }

  append(...items) {
    this.children.push(...items);
  }

  set textContent(text) {
    this.children = [String(text)];
  }

  get textContent() {
    return this.children.map((child) => (typeof child === "string" ? child : child.textContent)).join("");
  }
}

globalThis.Node = FakeNode;
globalThis.document = { createElement: (tagName) => new FakeElement(tagName) };

const { flowChartOption, flowDiagram } = await import("./flows.js");

const theme = {
  ink: "#000",
  inkFaint: "#666",
  surface: "#fff",
  ruleStrong: "#ccc",
  lineDirect: "#567",
  lineVPN: "#176",
  warn: "#940",
  fontText: "sans-serif",
  fontMono: "monospace",
  animate: false,
};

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

test("every formatter shows names and addresses as text, never as markup", () => {
  const hostileName = "<img src=x onerror=alert(1)>";
  const diagram = flowDiagram(flows([
    container(hostileName, { kind: "proxy", proxy: { container: hostileName, endpoint: proxyEndpoint } }, [
      destination(proxyEndpoint, 4),
      destination("198.51.100.7:443", 2),
    ]),
    container("app-2", { kind: "shared_namespace", namespace_container: hostileName }, [destination("198.51.100.8:443", 1)]),
  ]));
  const option = flowChartOption(diagram, theme, 900);
  const formatters = findFormatters(option, []);
  assert.deepEqual(formatters.map(({ path }) => path).sort(), ["series.0.label", "tooltip"]);
  assert.equal(JSON.stringify(option).includes('"rich"'), false, "rich text would read {style|text} in a name as markup");

  const series = option.series[0];
  const items = [
    ...series.data.map((data) => ({ dataType: "node", data, name: data.name })),
    ...series.links.map((data) => ({ dataType: "edge", data })),
  ];
  let tooltipShowedHostileName = false;
  for (const { path, formatter } of formatters) {
    for (const params of items) {
      const content = formatter(params);
      if (path === "tooltip") {
        assert.ok(content instanceof FakeNode, `the tooltip formatter returned ${typeof content}; ECharts inserts a string as HTML, so build elements with textContent`);
        tooltipShowedHostileName ||= content.textContent.includes(hostileName);
      } else if (params.dataType === "node") {
        assert.equal(content, params.data.name, "a label is drawn on the canvas as plain text, so it must be the name unchanged");
      }
    }
  }
  assert.ok(tooltipShowedHostileName, "no tooltip showed the container's name");
});

function findFormatters(value, path) {
  if (typeof value !== "object" || value === null) {
    return [];
  }
  return Object.entries(value).flatMap(([key, child]) =>
    key === "formatter" && typeof child === "function"
      ? [{ path: path.join("."), formatter: child }]
      : findFormatters(child, [...path, key]),
  );
}
