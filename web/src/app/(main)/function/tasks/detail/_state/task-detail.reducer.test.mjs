import { initialTaskDetailState, taskDetailReducer } from "./task-detail.reducer.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("detailReset clears the previous task without discarding global catalog data", () => {
  const state = {
    ...initialTaskDetailState,
    detail: { task: { id: "task-1", status: "done" }, paused: false, loaded: true },
    pendingSummary: { total: 2, agents: [{ agent: "a", count: 2 }] },
    profiles: [{ id: 1, name: "default" }],
  };
  const next = taskDetailReducer(state, { type: "detailReset" });
  assert.deepEqual(next.detail, initialTaskDetailState.detail);
  assert.equal(next.profiles, state.profiles);
});
