import { chartColors, onColorSchemeChange, textTooltip } from "./charts.js";
import { withSince } from "./range.js";
import { element, formatBytes, formatTimeAgo } from "./text.js";

const routeKindLabels = {
  direct: "Direct",
  vpn: "VPN",
  proxy: "Proxy",
  possible_proxy: "Possible proxy",
  shared_namespace: "Shared network",
  host_network: "Host network",
};
const proxyRouteKinds = ["proxy", "possible_proxy"];
const goneAfterMilliseconds = 5 * 60_000;
const connectionMinutesFormat = new Intl.NumberFormat(undefined, { notation: "compact", maximumFractionDigits: 1 });
const bucketTimeFormat = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" });

const chartElementsByContainer = new Map();
const chartResizeObserver = new ResizeObserver((entries) => {
  for (const entry of entries) {
    window.echarts.getInstanceByDom(entry.target)?.resize();
  }
});
let latestLoadController;
let renderedLoad;

onColorSchemeChange(() => {
  if (renderedLoad) {
    renderRows(renderedLoad.rows, renderedLoad.trafficByContainer);
  }
});

export async function refreshContainerRows() {
  latestLoadController?.abort();
  const loadController = new AbortController();
  latestLoadController = loadController;
  const notice = document.getElementById("containers-notice");
  try {
    const rows = await fetchJSON(withSince("api/containers"), loadController.signal);
    const trafficEntries = await Promise.all(
      rows.containers.filter(hasOwnTraffic).map(async (container) => [container.name, await fetchTraffic(container.name, loadController.signal)]),
    );
    if (loadController.signal.aborted) {
      return;
    }
    const trafficByContainer = new Map(trafficEntries);
    renderRows(rows, trafficByContainer);
    renderedLoad = { rows, trafficByContainer };
    notice.hidden = true;
  } catch (error) {
    if (loadController.signal.aborted || error instanceof ServerUnreachableError) {
      return;
    }
    if (!(error instanceof ServerError)) {
      throw error;
    }
    notice.textContent = `Can't load the containers: ${error.message}. This page tries again every minute.`;
    notice.hidden = false;
  }
}

class ServerError extends Error {}

class ServerUnreachableError extends Error {}

async function fetchJSON(path, signal) {
  let response;
  try {
    response = await fetch(path, { cache: "no-store", signal });
  } catch (error) {
    throw signal.aborted ? error : new ServerUnreachableError("can't reach Wayout", { cause: error });
  }
  if (!response.ok) {
    throw new ServerError(`the server answered ${response.status}`);
  }
  return response.json();
}

async function fetchTraffic(containerName, signal) {
  try {
    return await fetchJSON(withSince(`api/containers/${encodeURIComponent(containerName)}/traffic`), signal);
  } catch (error) {
    if (signal.aborted) {
      throw error;
    }
    return undefined;
  }
}

function hasOwnTraffic(container) {
  return container.route.kind !== "host_network" && container.route.kind !== "shared_namespace";
}

function renderRows(rows, trafficByContainer) {
  const colors = chartColors();
  const rangeEnd = new Date(rows.to);
  const routesByContainer = new Map(rows.containers.map((container) => [container.name, container.route]));
  document.getElementById("containers-range").textContent = rangeDescription(new Date(rows.from), rangeEnd);

  const usedChartElements = new Map();
  const charts = [];
  const items = [hostItem(rows)];
  for (const container of rows.containers) {
    const line = lineKind(container.route, routesByContainer);
    const trafficCell = element("div", "row-traffic");
    if (hasOwnTraffic(container)) {
      const traffic = trafficByContainer.get(container.name);
      const series = trafficSeries(traffic, container.route.kind);
      if (series) {
        const chartElement = chartElementsByContainer.get(container.name) ?? element("div", "traffic-chart");
        usedChartElements.set(container.name, chartElement);
        chartElement.setAttribute("aria-hidden", "true");
        trafficCell.append(chartElement, trafficTotals(series));
        const color = line === "vpn" ? colors.lineVPN : colors.lineDirect;
        charts.push({ chartElement, option: trafficOption(container.name, traffic, series, color, colors) });
      } else if (traffic) {
        trafficCell.append(element("p", "row-note", `No ${container.route.kind === "vpn" ? "tunnel traffic" : "traffic"} recorded in this range.`));
      } else {
        trafficCell.append(element("p", "row-note", "Can't load its traffic."));
      }
    } else if (container.route.kind === "host_network") {
      trafficCell.append(element("p", "row-note", "Counted as the server's own traffic, which Wayout doesn't record."));
    } else {
      trafficCell.append(element("p", "row-note", `Counted under ${container.route.namespace_container}, whose network it uses.`));
    }
    const item = containerItem(container, routesByContainer, rangeEnd, trafficCell);
    item.dataset.line = line;
    items.push(item);
  }

  for (const [containerName, chartElement] of chartElementsByContainer) {
    if (!usedChartElements.has(containerName)) {
      chartResizeObserver.unobserve(chartElement);
      window.echarts.getInstanceByDom(chartElement)?.dispose();
    }
  }
  chartElementsByContainer.clear();
  for (const [containerName, chartElement] of usedChartElements) {
    chartElementsByContainer.set(containerName, chartElement);
  }

  document.getElementById("container-list").replaceChildren(...items);
  for (const { chartElement, option } of charts) {
    const chart = window.echarts.getInstanceByDom(chartElement) ?? window.echarts.init(chartElement);
    chart.setOption(option, { notMerge: true });
    chartResizeObserver.observe(chartElement);
  }
}

function hostItem(rows) {
  const item = element("li", "container-row container-row-host");
  item.dataset.route = "host";
  item.dataset.line = "direct";
  const identity = element("div", "row-identity");
  identity.append(element("span", "row-kind", "Host"), element("span", "row-name row-name-host", "This server"));
  const hostNetworkContainers = rows.containers.filter((container) => container.route.kind === "host_network").map((container) => container.name);
  if (hostNetworkContainers.length > 0) {
    identity.append(element("span", "row-detail", `Also counts ${hostNetworkContainers.join(", ")}, on its network.`));
  }
  const traffic = element("div", "row-traffic");
  traffic.append(element("p", "row-note", "Wayout doesn't record the server's own traffic."));
  item.append(identity, element("div", "row-bypass"), traffic, destinationsCell(rows.host.top_destinations));
  return item;
}

function containerItem(container, routesByContainer, rangeEnd, traffic) {
  const route = container.route;
  const item = element("li", "container-row");
  item.dataset.route = route.kind;
  if (proxyRouteKinds.includes(route.kind) && container.bypass_destinations > 0) {
    item.classList.add("has-bypasses");
  }

  const identity = element("div", "row-identity");
  identity.append(element("span", "row-kind", routeKindLabels[route.kind] ?? route.kind), element("span", "row-name", container.name));
  identity.append(routeDetail(route, routesByContainer, rangeEnd));
  if (rangeEnd - new Date(container.last_seen_at) > goneAfterMilliseconds) {
    item.classList.add("is-gone");
    identity.append(element("span", "row-detail row-last-seen", `Last seen ${formatTimeAgo(container.last_seen_at, rangeEnd)}`));
  }

  const bypass = element("div", "row-bypass");
  if (proxyRouteKinds.includes(route.kind)) {
    bypass.append(...bypassContent(container.bypass_destinations));
  }

  let destinations;
  if (route.kind === "host_network") {
    destinations = noteCell("row-destinations", "Listed under this server.");
  } else if (route.kind === "shared_namespace") {
    destinations = noteCell("row-destinations", `Listed under ${route.namespace_container}.`);
  } else {
    destinations = destinationsCell(container.top_destinations);
  }

  item.append(identity, bypass, traffic, destinations);
  return item;
}

function routeDetail(route, routesByContainer, rangeEnd) {
  const detail = element("span", "row-detail");
  switch (route.kind) {
    case "proxy":
    case "possible_proxy":
      detail.append("via ");
      if (route.proxy.container) {
        detail.append(element("span", "row-detail-name", route.proxy.container), " at ");
      }
      detail.append(element("span", "address", route.proxy.endpoint));
      if (route.kind === "possible_proxy") {
        detail.append(", not verified");
      } else if (route.proxy.last_used_at) {
        detail.append(`, last used ${formatTimeAgo(route.proxy.last_used_at, rangeEnd)}`);
      }
      break;
    case "shared_namespace": {
      detail.append("Uses ", element("span", "row-detail-name", route.namespace_container), "'s network");
      const ownerRoute = routesByContainer.get(route.namespace_container);
      if (ownerRoute) {
        detail.append(` (${routeKindLabels[ownerRoute.kind] ?? ownerRoute.kind})`);
      }
      break;
    }
    case "host_network":
      detail.append("Uses this server's network");
      break;
    case "vpn":
      detail.append("Through its own tunnel");
      break;
    case "direct":
      detail.append("Straight out of this server");
      break;
  }
  return detail;
}

function bypassContent(bypassDestinations) {
  if (bypassDestinations === 0) {
    return [element("span", "bypass-none", "No bypasses"), element("span", "bypass-note", "No public destination reached directly while on this route.")];
  }
  const count = element("span", "bypass-count");
  count.append(element("strong", "bypass-number", String(bypassDestinations)), ` ${bypassDestinations === 1 ? "bypass" : "bypasses"}`);
  const explanation = bypassDestinations === 1
    ? "Public destination reached directly, not through the proxy."
    : "Different public destinations reached directly, not through the proxy.";
  return [count, element("span", "bypass-note", explanation)];
}

function destinationsCell(destinations) {
  if (destinations.length === 0) {
    return noteCell("row-destinations", "None in this range.");
  }
  const cell = element("div", "row-destinations");
  const list = element("ol", "destination-list");
  const mostConnectionMinutes = Math.max(...destinations.map((destination) => destination.connection_minutes));
  for (const destination of destinations) {
    const item = element("li", "destination");
    const meter = element("span", "destination-meter");
    meter.style.setProperty("--share", String(destination.connection_minutes / mostConnectionMinutes));
    const minutes = element("span", "destination-minutes", connectionMinutesFormat.format(destination.connection_minutes));
    minutes.title = `${destination.connection_minutes} connection-minutes`;
    minutes.append(element("span", "visually-hidden", " connection-minutes"));
    const where = element("span", "destination-where");
    const address = element("span", "address");
    const portStartIndex = destination.destination.lastIndexOf(":") + 1;
    address.append(destination.destination.slice(0, portStartIndex), element("wbr"), destination.destination.slice(portStartIndex));
    where.append(address);
    if (destination.network_owner) {
      const networkOwner = element("span", "destination-owner", destination.network_owner.name);
      networkOwner.title = `${destination.network_owner.name}, AS${destination.network_owner.as_number}`;
      networkOwner.append(element("span", "destination-as-number", ` AS${destination.network_owner.as_number}`));
      where.append(networkOwner);
    }
    item.append(
      where,
      element("span", "destination-protocol", destination.protocol),
      meter,
      minutes,
    );
    list.append(item);
  }
  cell.append(list);
  return cell;
}

function noteCell(className, text) {
  const cell = element("div", className);
  cell.append(element("p", "row-note", text));
  return cell;
}

function trafficSeries(traffic, routeKind) {
  if (!traffic) {
    return undefined;
  }
  const throughTunnel = routeKind === "vpn";
  const bytesOf = (bucket) => (throughTunnel ? bucket.tunnel : bucket);
  const received = traffic.buckets.map((bucket) => bytesOf(bucket)?.received_bytes ?? null);
  const sent = traffic.buckets.map((bucket) => bytesOf(bucket)?.transmitted_bytes ?? null);
  if (received.every((value) => value === null)) {
    return undefined;
  }
  const sum = (values) => values.reduce((total, value) => total + (value ?? 0), 0);
  return {
    throughTunnel,
    received,
    sent,
    receivedTotal: sum(received),
    sentTotal: sum(sent),
  };
}

function trafficTotals(series) {
  const totals = element("p", "traffic-totals");
  if (series.throughTunnel) {
    totals.append(element("span", "traffic-label", "Tunnel"));
  }
  totals.append(
    element("span", "traffic-in", `${formatBytes(series.receivedTotal)} in`),
    element("span", "traffic-out", `${formatBytes(series.sentTotal)} out`),
  );
  return totals;
}

function trafficOption(containerName, traffic, series, lineColor, colors) {
  const largestReceived = Math.max(1, ...series.received);
  const largestSent = Math.max(1, ...series.sent);
  const bucketMilliseconds = traffic.bucket_seconds * 1000;
  return {
    animation: false,
    grid: { left: 0, right: 0, top: 1, bottom: 1 },
    xAxis: [
      { type: "category", show: false, data: traffic.buckets.map((bucket) => bucket.start) },
      { type: "category", show: false, data: traffic.buckets.map((bucket) => bucket.start) },
    ],
    yAxis: { type: "value", show: false, min: -largestSent, max: largestReceived },
    tooltip: textTooltip("axis", colors, (params) => {
      const bucketIndex = params[0].dataIndex;
      const start = new Date(traffic.buckets[bucketIndex].start);
      return trafficTooltip(containerName, series, bucketIndex, start, new Date(start.getTime() + bucketMilliseconds));
    }),
    series: [
      {
        type: "bar",
        xAxisIndex: 1,
        data: series.received.map((value) => (value === null ? null : 0)),
        barCategoryGap: 0,
        barMinHeight: 1,
        silent: true,
        itemStyle: { color: colors.ruleStrong },
      },
      {
        type: "bar",
        data: series.received,
        barGap: "-100%",
        barCategoryGap: "15%",
        itemStyle: { color: lineColor },
      },
      {
        type: "bar",
        data: series.sent.map((value) => (value === null ? null : -value)),
        itemStyle: { color: lineColor, opacity: 0.45 },
      },
    ],
  };
}

function trafficTooltip(containerName, series, bucketIndex, start, end) {
  const tooltipContent = element("div", "chart-tooltip-content");
  tooltipContent.append(element("div", "chart-tooltip-title", containerName), element("div", "chart-tooltip-time", bucketTimeFormat.formatRange(start, end)));
  if (series.received[bucketIndex] === null) {
    tooltipContent.append(element("div", "chart-tooltip-missing", "Nothing recorded"));
    return tooltipContent;
  }
  const values = element("dl", "chart-tooltip-values");
  for (const [label, value] of [["In", series.received[bucketIndex]], ["Out", series.sent[bucketIndex]]]) {
    values.append(element("dt", "", label), element("dd", "", formatBytes(value)));
  }
  tooltipContent.append(values);
  return tooltipContent;
}

function lineKind(route, routesByContainer) {
  const kind = route.kind === "shared_namespace" ? routesByContainer.get(route.namespace_container)?.kind : route.kind;
  return kind === "vpn" || proxyRouteKinds.includes(kind) ? "vpn" : "direct";
}

function rangeDescription(from, to) {
  const hours = Math.round((to - from) / 3_600_000);
  if (hours <= 1) {
    return "Each container's route, traffic and most-used destinations over the last hour.";
  }
  if (hours < 48) {
    return `Each container's route, traffic and most-used destinations over the last ${hours} hours.`;
  }
  return `Each container's route, traffic and most-used destinations over the last ${Math.round(hours / 24)} days.`;
}
