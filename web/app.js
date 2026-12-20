import { setUpFlowDiagram } from "./flows.js";
import { onRangeChange, setUpRangePicker } from "./range.js";
import { renderRoutes } from "./routes.js";
import { refreshContainerRows } from "./rows.js";
import { element, formatBytes, formatClock, formatTimeAgo } from "./text.js";

const refreshInterval = 60_000;
let refreshTimer;

setUpRangePicker(document.getElementById("range-picker"));
setUpFlowDiagram(document.getElementById("flow-diagram"));
onRangeChange(refreshContainerRows);
document.addEventListener("visibilitychange", () => {
  if (!document.hidden) {
    refresh();
  }
});
refresh();

async function refresh() {
  const connectionNotice = document.getElementById("connection-notice");
  refreshContainerRows();
  try {
    const response = await fetch("api/summary", { cache: "no-store" });
    if (!response.ok) {
      throw new Error(`the summary answered ${response.status}`);
    }
    renderSummary(await response.json(), new Date());
    connectionNotice.hidden = true;
    document.body.classList.remove("stale");
  } catch {
    connectionNotice.textContent = "Can't reach Wayout. This page tries again every minute.";
    connectionNotice.hidden = false;
    document.body.classList.add("stale");
  }
  clearTimeout(refreshTimer);
  if (!document.hidden) {
    refreshTimer = setTimeout(refresh, refreshInterval);
  }
}

function renderSummary(summary, now) {
  const updatedAt = document.getElementById("updated-at");
  if (summary.updated_at) {
    const time = element("time", "", formatTimeAgo(summary.updated_at, now));
    time.dateTime = summary.updated_at;
    time.title = formatClock(summary.updated_at);
    updatedAt.replaceChildren(time);
  } else {
    updatedAt.replaceChildren("Nothing yet");
  }
  document.getElementById("database-size").textContent = formatBytes(summary.database_bytes);
  document.getElementById("empty-notice").hidden = Boolean(summary.updated_at);
  renderRoutes(document.getElementById("route-list"), summary.routes, now);
}
