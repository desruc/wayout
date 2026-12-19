const ranges = ["1h", "24h", "7d", "30d"];
const defaultRange = "24h";
const rangeChangeListeners = [];

export function setUpRangePicker(picker) {
  const selected = selectedRange();
  for (const input of picker.querySelectorAll("input[name=range]")) {
    input.checked = input.value === selected;
  }
  picker.addEventListener("change", (event) => {
    const chosenRange = event.target.value;
    if (!ranges.includes(chosenRange)) {
      return;
    }
    const url = new URL(window.location.href);
    url.searchParams.set("range", chosenRange);
    window.history.replaceState(null, "", url);
    for (const listener of rangeChangeListeners) {
      listener(chosenRange);
    }
  });
}

export function onRangeChange(listener) {
  rangeChangeListeners.push(listener);
}

export function withSince(path) {
  return `${path}?since=${encodeURIComponent(selectedRange())}`;
}

function selectedRange() {
  const requestedRange = new URL(window.location.href).searchParams.get("range");
  return ranges.includes(requestedRange) ? requestedRange : defaultRange;
}
