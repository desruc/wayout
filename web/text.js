const clockFormat = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" });
const byteUnits = ["byte", "kilobyte", "megabyte", "gigabyte", "terabyte"];

export function element(tagName, className, text) {
  const created = document.createElement(tagName);
  if (className) {
    created.className = className;
  }
  if (text !== undefined) {
    created.textContent = text;
  }
  return created;
}

export function formatClock(timestamp) {
  return clockFormat.format(new Date(timestamp));
}

export function formatTimeAgo(timestamp, now) {
  const minutesAgo = Math.floor((now - new Date(timestamp)) / 60_000);
  if (minutesAgo < 1) {
    return "just now";
  }
  if (minutesAgo < 60) {
    return `${minutesAgo} min ago`;
  }
  const hoursAgo = Math.floor(minutesAgo / 60);
  if (hoursAgo < 24) {
    return `${hoursAgo} h ago`;
  }
  const daysAgo = Math.floor(hoursAgo / 24);
  return daysAgo === 1 ? "1 day ago" : `${daysAgo} days ago`;
}

export function formatBytes(byteCount) {
  let unitIndex = 0;
  let value = byteCount;
  while (value >= 1000 && unitIndex < byteUnits.length - 1) {
    value /= 1000;
    unitIndex++;
  }
  return new Intl.NumberFormat(undefined, {
    style: "unit",
    unit: byteUnits[unitIndex],
    unitDisplay: unitIndex === 0 ? "long" : "short",
    maximumFractionDigits: value < 10 && unitIndex > 0 ? 1 : 0,
  }).format(value);
}
