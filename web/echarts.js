let loadingECharts;

export function loadECharts() {
  loadingECharts ??= import("./vendor/echarts/echarts.min.js").then(
    () => globalThis.echarts,
    (error) => {
      loadingECharts = undefined;
      throw error;
    },
  );
  return loadingECharts;
}
