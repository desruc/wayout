import { element, formatClock, formatTimeAgo } from "./text.js";

const statusLabels = {
  checked: "Checked",
  failed: "Check failed",
  pending: "Waiting",
  not_checked: "Not checked",
  off: "Checks off",
};

const proxyVerdictLabels = {
  proxy: "Proxy",
  proxy_needs_password: "Proxy that needs a password",
  proxy_check_failed: "Proxy whose check failed",
  not_verified: "Possible proxy, not verified",
};

export function renderRoutes(list, routes, now) {
  list.replaceChildren(...routes.map((route) => routeItem(route, now)));
}

function routeItem(route, now) {
  const item = element("li", `route route-${route.kind}`);
  item.dataset.status = route.status;

  const heading = element("div", "route-heading");
  const title = element("h2", "route-title");
  if (route.kind === "direct") {
    title.append(element("span", "route-kind", "Direct"));
    title.append(" ", element("span", "route-name", "This server"));
  } else {
    title.append(element("span", "route-kind", "VPN"));
    title.append(" ", element("span", "route-name", route.container));
  }
  heading.append(title, element("span", "status", statusLabels[route.status] ?? route.status));
  item.append(heading);

  item.append(exitIPBlock(route, now));

  if (route.proxies?.length > 0) {
    const proxies = element("ul", "proxies");
    proxies.setAttribute("aria-label", "Proxies");
    for (const proxy of route.proxies) {
      const proxyItem = element("li", "proxy");
      proxyItem.dataset.verdict = proxy.verdict;
      proxyItem.append(
        element("span", "address", proxy.endpoint),
        element("span", "proxy-verdict", proxyVerdictLabels[proxy.verdict] ?? proxy.verdict),
        ...(proxy.last_used_at ? [element("span", "proxy-last-used", `Last used ${formatTimeAgo(proxy.last_used_at, now)}`)] : []),
      );
      proxies.append(proxyItem);
    }
    item.append(proxies);
  }
  return item;
}

function exitIPBlock(route, now) {
  const block = element("div", "exit-ip");
  block.append(element("span", "exit-ip-label", "Exit IP"));
  switch (route.status) {
    case "checked":
      block.append(element("span", "address exit-ip-value", route.exit_ip));
      block.append(checkedAtLine("Checked", route.checked_at, now));
      break;
    case "failed":
      block.append(element("span", "exit-ip-value exit-ip-missing", "None found"));
      block.append(checkedAtLine("Last check", route.checked_at, now));
      break;
    case "pending":
      block.append(element("span", "exit-ip-value exit-ip-missing", "Not checked yet"));
      block.append(element("span", "exit-ip-note", "Waiting for the first check."));
      break;
    case "not_checked":
      block.append(element("span", "exit-ip-value exit-ip-missing", "Unknown"));
      block.append(element("span", "exit-ip-note", "Needs a proxy in it that a probe verified."));
      break;
    case "off":
      block.append(element("span", "exit-ip-value exit-ip-missing", "Not checked"));
      block.append(element("span", "exit-ip-note", "Exit-IP checks are off (WAYOUT_EXIT_IP_CHECK=false)."));
      break;
    default:
      block.append(element("span", "exit-ip-value exit-ip-missing", "Unknown"));
  }
  return block;
}

function checkedAtLine(label, checkedAt, now) {
  const line = element("span", "exit-ip-note");
  const time = element("time", "", formatTimeAgo(checkedAt, now));
  time.dateTime = checkedAt;
  time.title = formatClock(checkedAt);
  line.append(`${label} `, time);
  return line;
}
