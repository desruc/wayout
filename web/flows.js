import { loadECharts } from "./echarts.js";
import { onRangeChange, withSince } from "./range.js";
import { element } from "./text.js";

const refreshInterval = 60_000;
const destinationsPerWayOut = 10;
const wideLayoutMinimumWidth = 640;
const nodeWidth = 10;
const headingHeight = 30;
const directWayOut = { id: "way-out:direct", name: "Direct", kind: "direct" };
const connectionMinuteFormat = new Intl.NumberFormat();

const legendEntries = [
  { role: "direct", text: "Direct" },
  { role: "vpn", text: "Through a VPN, or a proxy in it" },
  { role: "possible-proxy", text: "To a possible proxy, not verified" },
  { role: "not-through-proxy", text: "Not through the container's proxy" },
];

export function setUpFlowDiagram(section) {
  const view = buildSection(section);
  let diagram;
  let chart;
  let renderedWidth = 0;
  let requestController;
  let refreshTimer;

  async function refresh() {
    requestController?.abort();
    const controller = new AbortController();
    requestController = controller;
    clearTimeout(refreshTimer);
    section.classList.add("flows-loading");
    try {
      const response = await fetch(withSince("api/flows"), { cache: "no-store", signal: controller.signal });
      if (!response.ok) {
        throw new Error(`the flows answered ${response.status}`);
      }
      const flows = await response.json();
      await loadECharts();
      if (controller !== requestController) {
        return;
      }
      diagram = flowDiagram(flows);
      view.range.textContent = describeRange(flows.from, flows.to);
      view.failure.hidden = true;
      section.classList.remove("flows-stale");
      render();
    } catch {
      if (controller.signal.aborted) {
        return;
      }
      view.failure.textContent = "Can't load the flow diagram. This page tries again every minute.";
      view.failure.hidden = false;
      section.classList.add("flows-stale");
    }
    section.classList.remove("flows-loading");
    if (!document.hidden) {
      refreshTimer = setTimeout(refresh, refreshInterval);
    }
  }

  function render() {
    if (!diagram) {
      return;
    }
    const hasFlows = diagram.links.length > 0;
    view.empty.hidden = hasFlows;
    view.chart.hidden = !hasFlows;
    renderLegend(view.legend, diagram.roles);
    renderMemberships(view.memberships, diagram.memberships);
    if (!hasFlows) {
      chart?.dispose();
      chart = undefined;
      renderedWidth = 0;
      return;
    }
    renderedWidth = view.chart.clientWidth;
    view.chart.style.height = `${chartHeight(diagram)}px`;
    view.chart.setAttribute("aria-label", diagram.summary);
    chart ??= globalThis.echarts.init(view.chart, null, { renderer: "canvas" });
    chart.setOption(flowChartOption(diagram, readTheme(), renderedWidth), { notMerge: true });
    chart.resize();
  }

  onRangeChange(refresh);
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) {
      refresh();
    }
  });
  window.matchMedia("(prefers-color-scheme: dark)").addEventListener("change", render);
  new ResizeObserver(() => {
    if (!view.chart.hidden && view.chart.clientWidth !== renderedWidth) {
      render();
    }
  }).observe(view.chart);
  refresh();
}

export function flowDiagram(flows) {
  const containersByName = new Map(flows.containers.map((container) => [container.name, container]));
  const hostNetworkNames = flows.containers.filter((container) => container.route.kind === "host_network").map((container) => container.name);
  const sources = [
    {
      id: "host",
      name: "This server",
      wayOut: { kind: "direct" },
      destinations: flows.host.destinations,
      otherDestinations: flows.host.other_destinations,
      total: totalConnectionMinutes(flows.host.destinations, flows.host.other_destinations),
      tooltip: [
        line("title", "This server"),
        line("note", hostNetworkNames.length > 0
          ? `The server itself, and the containers on its network: ${hostNetworkNames.join(", ")}.`
          : "The server itself, outside any container."),
      ],
    },
  ];
  const quietNames = [];
  for (const container of flows.containers) {
    const total = totalConnectionMinutes(container.destinations, container.other_destinations);
    if (total === 0) {
      if (container.route.kind !== "host_network" && container.route.kind !== "shared_namespace") {
        quietNames.push(container.name);
      }
      continue;
    }
    sources.push({
      id: `container:${container.name}`,
      name: container.name,
      wayOut: wayOutOf(container, containersByName),
      destinations: container.destinations,
      otherDestinations: container.other_destinations,
      total,
      tooltip: [line("title-address", container.name), line("note", `Route: ${routeDescription(container.route)}`)],
    });
  }

  const graph = new FlowGraph();
  const drawnSources = sources.filter((source) => source.total > 0);
  for (const source of drawnSources) {
    for (const destination of source.destinations) {
      graph.addFlow(source, passageOf(source.wayOut, destination), destination, destination.connection_minutes);
    }
    if (source.otherDestinations.connection_minutes > 0) {
      graph.addFlow(source, passageOf(source.wayOut, undefined), undefined, source.otherDestinations.connection_minutes);
    }
  }
  return graph.diagram(drawnSources, {
    hostNetwork: hostNetworkNames,
    sharedNamespace: flows.containers
      .filter((container) => container.route.kind === "shared_namespace")
      .map((container) => ({ name: container.name, owner: container.route.namespace_container })),
    quiet: quietNames,
  });
}

export function flowChartOption(diagram, theme, width) {
  const wide = width >= wideLayoutMinimumWidth;
  const sideLabelWidth = Math.min(170, Math.floor(width / 5));
  const sideMargin = wide ? sideLabelWidth + 8 : 0;
  const middleX = sideMargin + (width - 2 * sideMargin - nodeWidth) / 2;
  const labelPositions = wide ? ["left", "right", "right"] : ["right", "left", "left"];
  const labelWidths = wide
    ? [sideLabelWidth, sideLabelWidth, sideLabelWidth]
    : [Math.floor(width * 0.3), Math.floor(width * 0.28), Math.floor(width / 2) - 2 * nodeWidth];
  const linkColors = {
    direct: { color: theme.lineDirect, opacity: 0.4 },
    vpn: { color: theme.lineVPN, opacity: 0.45 },
    "possible-proxy": { color: theme.lineVPN, opacity: 0.18 },
    "not-through-proxy": { color: theme.warn, opacity: 0.6 },
  };
  const nodeColors = { direct: theme.lineDirect, vpn: theme.lineVPN, destination: theme.inkFaint, other: theme.ruleStrong };

  return {
    animation: theme.animate,
    animationDuration: 400,
    animationDurationUpdate: 300,
    textStyle: { fontFamily: theme.fontText },
    tooltip: {
      trigger: "item",
      confine: true,
      className: "flow-tooltip",
      transitionDuration: 0,
      padding: [8, 10],
      backgroundColor: theme.surface,
      borderColor: theme.ruleStrong,
      textStyle: { color: theme.ink, fontFamily: theme.fontText, fontSize: 12 },
      formatter: (params) => tooltipContent(params.data.tooltip),
    },
    graphic: [
      columnHeading("Container", wide ? sideMargin - 6 : 0, wide ? "right" : "left", theme),
      columnHeading("Way out", middleX, "left", theme),
      columnHeading("Destination", wide ? width - sideMargin + 6 : width, wide ? "left" : "right", theme),
    ],
    series: [
      {
        type: "sankey",
        left: sideMargin,
        right: sideMargin,
        top: headingHeight,
        bottom: 6,
        nodeWidth,
        nodeGap: 12,
        nodeAlign: "justify",
        layoutIterations: 0,
        draggable: false,
        emphasis: { focus: "trajectory", lineStyle: { opacity: 0.75 } },
        label: {
          formatter: (params) => params.data.name,
          color: theme.ink,
          fontSize: wide ? 12 : 11,
          overflow: "truncate",
          textBorderColor: theme.surface,
          textBorderWidth: 3,
        },
        lineStyle: { curveness: 0.5 },
        data: diagram.nodes.map((node) => ({
          id: node.id,
          name: node.name,
          depth: node.depth,
          tooltip: node.tooltip,
          itemStyle: { color: nodeColors[node.color], borderWidth: 0 },
          label: {
            position: labelPositions[node.depth],
            width: labelWidths[node.depth],
            fontFamily: node.depth === 1 ? theme.fontText : theme.fontMono,
            fontWeight: node.depth === 1 ? 600 : 400,
          },
        })),
        links: diagram.links.map((link) => ({
          source: link.source,
          target: link.target,
          value: link.value,
          tooltip: link.tooltip,
          lineStyle: linkColors[link.role],
        })),
      },
    ],
  };
}

class FlowGraph {
  wayOuts = new Map();
  sourceLinks = new Map();
  destinationsByWayOut = new Map();
  roles = new Set();

  addFlow(source, passage, destination, connectionMinutes) {
    const wayOut = this.wayOut(passage.wayOut);
    wayOut.total += connectionMinutes;
    this.roles.add(passage.role);
    const sourceLink = mapEntry(this.sourceLinks, `${source.id}\n${wayOut.id}\n${passage.role}`, () => ({
      source,
      wayOut,
      role: passage.role,
      endpoint: passage.endpoint,
      value: 0,
    }));
    sourceLink.value += connectionMinutes;
    if (passage.endsAtWayOut) {
      return;
    }
    const destinations = mapEntry(this.destinationsByWayOut, wayOut.id, () => new Map());
    const key = destination ? `${destination.protocol}/${destination.destination}` : "";
    const entry = mapEntry(destinations, key, () => ({ destination, total: 0, valuesByRole: new Map() }));
    entry.total += connectionMinutes;
    entry.valuesByRole.set(passage.role, (entry.valuesByRole.get(passage.role) ?? 0) + connectionMinutes);
  }

  wayOut(description) {
    return mapEntry(this.wayOuts, description.id, () => ({ ...description, total: 0 }));
  }

  diagram(drawnSources, memberships) {
    const wayOuts = [...this.wayOuts.values()].sort(
      (a, b) => Number(b.kind === "direct") - Number(a.kind === "direct") || a.name.localeCompare(b.name),
    );
    const wayOutOrder = new Map(wayOuts.map((wayOut, index) => [wayOut.id, index]));
    const primaryWayOutOrder = (source) => wayOutOrder.get(wayOutDescription(source.wayOut).id) ?? wayOuts.length;
    const sources = [...drawnSources].sort(
      (a, b) =>
        primaryWayOutOrder(a) - primaryWayOutOrder(b) ||
        Number(b.id === "host") - Number(a.id === "host") ||
        b.total - a.total ||
        a.name.localeCompare(b.name),
    );

    const nodes = [];
    const links = [];
    for (const source of sources) {
      nodes.push({
        id: source.id,
        name: source.name,
        depth: 0,
        color: wayOutDescription(source.wayOut).kind,
        tooltip: [...source.tooltip, line("value", formatConnectionMinutes(source.total))],
      });
    }
    for (const sourceLink of this.sourceLinks.values()) {
      links.push({
        source: sourceLink.source.id,
        target: sourceLink.wayOut.id,
        value: sourceLink.value,
        role: sourceLink.role,
        tooltip: [
          line("title", `${sourceLink.source.name} → ${sourceLink.wayOut.name}`),
          ...sourceLinkNotes(sourceLink),
          line("value", formatConnectionMinutes(sourceLink.value)),
        ],
      });
    }
    links.sort((a, b) => nodeIndex(nodes, a.source) - nodeIndex(nodes, b.source));

    for (const wayOut of wayOuts) {
      nodes.push({
        id: wayOut.id,
        name: wayOut.name,
        depth: 1,
        color: wayOut.kind,
        tooltip: [
          line("title", wayOut.name),
          line("note", wayOut.kind === "direct"
            ? "Out of this server's own connection."
            : "Wayout never records where traffic goes inside a tunnel. Its only destination here is the tunnel's own connection."),
          line("value", formatConnectionMinutes(wayOut.total)),
        ],
      });
    }

    const destinationNodeIDs = new Set();
    for (const wayOut of wayOuts) {
      const entries = [...(this.destinationsByWayOut.get(wayOut.id)?.values() ?? [])];
      const shown = entries
        .filter((entry) => entry.destination)
        .sort((a, b) => b.total - a.total || a.destination.destination.localeCompare(b.destination.destination))
        .slice(0, destinationsPerWayOut);
      const others = entries.filter((entry) => !shown.includes(entry));
      for (const entry of shown) {
        const { protocol, destination: address } = entry.destination;
        const id = `destination:${protocol}/${address}`;
        if (!destinationNodeIDs.has(id)) {
          destinationNodeIDs.add(id);
          nodes.push({
            id,
            name: protocol === "tcp" ? address : `${address} ${protocol.toUpperCase()}`,
            depth: 2,
            color: "destination",
            tooltip: [
              line("title-address", address),
              line("note", protocol.toUpperCase()),
              line("value", formatConnectionMinutes(this.destinationTotal(protocol, address))),
            ],
          });
        }
        for (const [role, value] of entry.valuesByRole) {
          links.push(destinationLink(wayOut, id, address, role, value));
        }
      }
      if (others.length > 0) {
        const id = `other:${wayOut.id}`;
        const otherValuesByRole = new Map();
        for (const entry of others) {
          for (const [role, value] of entry.valuesByRole) {
            otherValuesByRole.set(role, (otherValuesByRole.get(role) ?? 0) + value);
          }
        }
        const otherTotal = others.reduce((sum, entry) => sum + entry.total, 0);
        nodes.push({
          id,
          name: `Others · ${wayOut.name}`,
          depth: 2,
          color: "other",
          tooltip: [
            line("title", `Other destinations · ${wayOut.name}`),
            line("note", `Everything past the ${destinationsPerWayOut} shown for this way out, and past each container's top ${destinationsPerWayOut}, added up.`),
            line("value", formatConnectionMinutes(otherTotal)),
          ],
        });
        for (const [role, value] of otherValuesByRole) {
          links.push(destinationLink(wayOut, id, "other destinations", role, value));
        }
      }
    }

    const columnCounts = [0, 1, 2].map((depth) => nodes.filter((node) => node.depth === depth).length);
    return {
      nodes,
      links,
      roles: this.roles,
      memberships,
      columnCounts,
      summary: `Flow diagram: ${columnCounts[0]} sources, ${columnCounts[1]} ways out and ${columnCounts[2]} destinations, weighted by connection-minutes.`,
    };
  }

  destinationTotal(protocol, address) {
    let total = 0;
    for (const destinations of this.destinationsByWayOut.values()) {
      total += destinations.get(`${protocol}/${address}`)?.total ?? 0;
    }
    return total;
  }
}

function wayOutOf(container, containersByName) {
  const route = container.route;
  switch (route.kind) {
    case "direct":
    case "host_network":
      return { kind: "direct" };
    case "vpn":
      return { kind: "vpn", vpn: container.name };
    case "proxy":
    case "possible_proxy":
      return { kind: "proxy", vpn: route.proxy.container, endpoint: route.proxy.endpoint, verified: route.kind === "proxy" };
    case "shared_namespace": {
      const owner = containersByName.get(route.namespace_container);
      if (!owner) {
        throw new Error(`${container.name} shares the network of ${route.namespace_container}, which isn't in this range`);
      }
      return wayOutOf(owner, containersByName);
    }
    default:
      throw new Error(`${container.name} has a route kind the page doesn't know: ${route.kind}`);
  }
}

function passageOf(wayOut, destination) {
  switch (wayOut.kind) {
    case "direct":
      return { wayOut: directWayOut, role: "direct", endsAtWayOut: false };
    case "vpn":
      return { wayOut: wayOutDescription(wayOut), role: "vpn", endsAtWayOut: false };
    case "proxy":
      if (destination?.protocol === "tcp" && destination.destination === wayOut.endpoint) {
        return {
          wayOut: wayOutDescription(wayOut),
          role: wayOut.verified ? "vpn" : "possible-proxy",
          endpoint: wayOut.endpoint,
          endsAtWayOut: true,
        };
      }
      return { wayOut: directWayOut, role: "not-through-proxy", endpoint: wayOut.endpoint, endsAtWayOut: false };
  }
}

function wayOutDescription(wayOut) {
  if (wayOut.kind === "direct") {
    return directWayOut;
  }
  if (wayOut.vpn) {
    return { id: `way-out:vpn:${wayOut.vpn}`, name: `VPN · ${wayOut.vpn}`, kind: "vpn" };
  }
  return { id: `way-out:proxy:${wayOut.endpoint}`, name: `Proxy ${wayOut.endpoint}`, kind: "vpn" };
}

function routeDescription(route) {
  switch (route.kind) {
    case "direct":
      return "Direct";
    case "host_network":
      return "on this server's network";
    case "vpn":
      return "its own VPN tunnel";
    case "proxy":
      return `the proxy at ${route.proxy.endpoint}${route.proxy.container ? ` in ${route.proxy.container}` : ""}`;
    case "possible_proxy":
      return `${route.proxy.endpoint}${route.proxy.container ? ` in ${route.proxy.container}` : ""}, a possible proxy that wasn't verified`;
    case "shared_namespace":
      return `shares the network of ${route.namespace_container}`;
  }
}

function sourceLinkNotes(sourceLink) {
  switch (sourceLink.role) {
    case "vpn":
      return sourceLink.endpoint
        ? [line("note", `Through the proxy at ${sourceLink.endpoint}. Where it goes from there isn't recorded.`)]
        : [];
    case "possible-proxy":
      return [line("note", `To ${sourceLink.endpoint}, a possible proxy that wasn't verified. Where it goes from there isn't recorded.`)];
    case "not-through-proxy":
      return [line("note", `Not through its proxy at ${sourceLink.endpoint}: a bypass, a local address, or traffic from before its route changed.`)];
    default:
      return [];
  }
}

function destinationLink(wayOut, target, targetName, role, value) {
  const notes = role === "not-through-proxy" ? [line("note", "From containers that use a proxy, not through it.")] : [];
  return {
    source: wayOut.id,
    target,
    value,
    role,
    tooltip: [line("title", `${wayOut.name} → ${targetName}`), ...notes, line("value", formatConnectionMinutes(value))],
  };
}

function tooltipContent(lines) {
  const content = element("div", "flow-tooltip-content");
  for (const { style, text } of lines) {
    content.append(element("div", `flow-tooltip-${style}`, text));
  }
  return content;
}

function columnHeading(text, x, align, theme) {
  return {
    type: "text",
    x,
    y: 4,
    silent: true,
    style: { text: text.toUpperCase(), fill: theme.inkFaint, fontFamily: theme.fontText, fontSize: 11, fontWeight: 600, align, verticalAlign: "top" },
  };
}

function buildSection(section) {
  const heading = element("div", "section-heading");
  const title = element("h2", "", "Where traffic goes");
  title.id = "flows-heading";
  const range = element("p", "", "");
  heading.append(title, range);

  const card = element("div", "flow-card");
  const legend = element("ul", "flow-legend");
  legend.setAttribute("aria-label", "Colours");
  const chart = element("div", "flow-chart");
  chart.setAttribute("role", "img");
  const empty = element("p", "flow-empty", "No connections recorded in this range.");
  empty.hidden = true;
  const notes = element("div", "flow-notes");
  notes.append(
    element("p", "", "Band widths are connection-minutes: each connection counts once for every minute it was seen open. They show how many connections and for how long, not how much data."),
    element("p", "", "Wayout never records where traffic goes inside a tunnel. Traffic to a VPN, or to a proxy in it, ends at the VPN here, and a VPN container's only destination is the tunnel's own connection."),
  );
  const memberships = element("div", "flow-memberships");
  card.append(legend, chart, empty, notes, memberships);

  const failure = element("p", "notice", "");
  failure.setAttribute("role", "status");
  failure.hidden = true;

  section.replaceChildren(heading, failure, card);
  return { range, legend, chart, empty, memberships, failure };
}

function renderLegend(legend, roles) {
  legend.replaceChildren(
    ...legendEntries
      .filter((entry) => roles.has(entry.role))
      .map((entry) => {
        const item = element("li", "flow-legend-item");
        item.dataset.role = entry.role;
        item.append(element("span", "flow-legend-swatch"), entry.text);
        return item;
      }),
  );
  legend.hidden = legend.children.length === 0;
}

function renderMemberships(container, memberships) {
  const paragraphs = [];
  if (memberships.hostNetwork.length > 0) {
    paragraphs.push(membershipLine("On this server's network, so counted as this server:", memberships.hostNetwork));
  }
  if (memberships.sharedNamespace.length > 0) {
    paragraphs.push(membershipLine(
      "Sharing another container's network, so counted under it:",
      memberships.sharedNamespace.map((member) => `${member.name} (in ${member.owner})`),
    ));
  }
  if (memberships.quiet.length > 0) {
    paragraphs.push(membershipLine("No connections in this range:", memberships.quiet));
  }
  container.replaceChildren(...paragraphs);
}

function membershipLine(label, names) {
  const paragraph = element("p", "");
  paragraph.append(element("span", "flow-memberships-label", label), " ");
  names.forEach((name, index) => {
    if (index > 0) {
      paragraph.append(", ");
    }
    paragraph.append(element("span", "address", name));
  });
  return paragraph;
}

function readTheme() {
  const style = getComputedStyle(document.documentElement);
  const read = (name) => style.getPropertyValue(name).trim();
  return {
    ink: read("--ink"),
    inkFaint: read("--ink-faint"),
    surface: read("--surface"),
    ruleStrong: read("--rule-strong"),
    lineDirect: read("--line-direct"),
    lineVPN: read("--line-vpn"),
    warn: read("--status-warn"),
    fontText: read("--font-text"),
    fontMono: read("--font-mono"),
    animate: !window.matchMedia("(prefers-reduced-motion: reduce)").matches,
  };
}

function chartHeight(diagram) {
  return headingHeight + Math.max(200, Math.max(...diagram.columnCounts) * 26);
}

function describeRange(from, to) {
  const hours = Math.round((new Date(to) - new Date(from)) / 3_600_000);
  const span = hours <= 1 ? "hour" : hours < 48 ? `${hours} hours` : `${Math.round(hours / 24)} days`;
  return `Each container, the way out it used, and where it connected, over the last ${span}.`;
}

function totalConnectionMinutes(destinations, otherDestinations) {
  return destinations.reduce((sum, destination) => sum + destination.connection_minutes, 0) + otherDestinations.connection_minutes;
}

function formatConnectionMinutes(count) {
  return `${connectionMinuteFormat.format(count)} connection-minute${count === 1 ? "" : "s"}`;
}

function line(style, text) {
  return { style, text };
}

function mapEntry(map, key, create) {
  if (!map.has(key)) {
    map.set(key, create());
  }
  return map.get(key);
}

function nodeIndex(nodes, id) {
  return nodes.findIndex((node) => node.id === id);
}
