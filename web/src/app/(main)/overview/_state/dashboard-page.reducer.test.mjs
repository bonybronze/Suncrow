import { dashboardPageReducer, initialDashboardPageState } from "./dashboard-page.reducer.ts";
import assert from "node:assert/strict";
import test from "node:test";

const live = {
  ...initialDashboardPageState.live,
  findings: [{ id: 1, severity: "high" }],
  pending: [{ id: 9 }],
  pendingTotal: 7,
};
const system = { ...initialDashboardPageState.system, assetCounts: { domain: 3 } };
const ops = { ...initialDashboardPageState.ops, scanJobTotal: 3 };

test("unchanged live and system polls keep the same state", () => {
  const s = [
    { type: "livePatched", patch: live },
    { type: "systemPatched", patch: system },
  ].reduce(dashboardPageReducer, initialDashboardPageState);
  const again = [
    { type: "livePatched", patch: structuredClone(live) },
    { type: "systemPatched", patch: structuredClone(system) },
  ].reduce(dashboardPageReducer, s);
  assert.equal(again, s);
  assert.equal(s.live.pendingTotal, 7);
});

test("a poll that changes one nested field updates it", () => {
  const s = dashboardPageReducer(initialDashboardPageState, { type: "livePatched", patch: live });
  const next = structuredClone(live);
  next.findings[0].severity = "low";
  assert.equal(dashboardPageReducer(s, { type: "livePatched", patch: next }).live.findings[0].severity, "low");
});

test("an ops poll updates the scan plane and dedupes unchanged snapshots", () => {
  const s = dashboardPageReducer(initialDashboardPageState, { type: "opsPatched", patch: ops });
  assert.equal(s.ops.scanJobTotal, 3);
  assert.equal(dashboardPageReducer(s, { type: "opsPatched", patch: structuredClone(ops) }), s);
});
