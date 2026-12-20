export function chartColors() {
  const style = getComputedStyle(document.documentElement);
  const read = (name) => style.getPropertyValue(name).trim();
  return {
    fontText: read("--font-text"),
    fontMono: read("--font-mono"),
    ink: read("--ink"),
    inkFaint: read("--ink-faint"),
    surface: read("--surface"),
    ruleStrong: read("--rule-strong"),
    lineDirect: read("--line-direct"),
    lineVPN: read("--line-vpn"),
    statusWarn: read("--status-warn"),
  };
}

export function onColorSchemeChange(listener) {
  window.matchMedia("(prefers-color-scheme: dark)").addEventListener("change", listener);
}

export function textTooltip(trigger, colors, buildContent) {
  return {
    trigger,
    appendTo: "body",
    transitionDuration: 0,
    padding: [6, 10],
    backgroundColor: colors.surface,
    borderColor: colors.ruleStrong,
    textStyle: { color: colors.ink, fontFamily: colors.fontText, fontSize: 12 },
    axisPointer: { type: "line", lineStyle: { color: colors.ruleStrong, width: 1 } },
    formatter: (params) => {
      const content = buildContent(params);
      if (!(content instanceof Node)) {
        throw new TypeError("a chart tooltip must be built from elements with textContent, because ECharts inserts a string as HTML");
      }
      return content;
    },
  };
}
