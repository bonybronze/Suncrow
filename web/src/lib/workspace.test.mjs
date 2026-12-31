import {
  parseWorkspaceTaskId,
  taskDetailHref,
  taskIntentWorkspaceHref,
  taskMainWorkspaceHref,
  taskWorkspaceHref,
} from "./workspace.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("taskWorkspaceHref targets the task directory", () => {
  assert.equal(taskWorkspaceHref("42"), "/function/workspace?path=tasks%2F42");
  assert.equal(taskWorkspaceHref("42", "main"), "/function/workspace?path=tasks%2F42%2Fmain");
  assert.equal(taskMainWorkspaceHref("42"), "/function/workspace?path=tasks%2F42%2Fmain");
  assert.equal(taskIntentWorkspaceHref("42", "37"), "/function/workspace?path=tasks%2F42%2Fi37");
  assert.equal(taskIntentWorkspaceHref("42", 37), "/function/workspace?path=tasks%2F42%2Fi37");
});

test("taskDetailHref round-trips the task id", () => {
  assert.equal(taskDetailHref("42"), "/function/tasks/detail?id=42");
});

test("parseWorkspaceTaskId only recognises numeric task paths", () => {
  assert.equal(parseWorkspaceTaskId(""), null);
  assert.equal(parseWorkspaceTaskId("tasks"), null);
  assert.equal(parseWorkspaceTaskId("tasks/42"), "42");
  assert.equal(parseWorkspaceTaskId("tasks/42/main"), "42");
  assert.equal(parseWorkspaceTaskId("tasks/42/i37/notes.md"), "42");
  assert.equal(parseWorkspaceTaskId("tasks/abc"), null);
  assert.equal(parseWorkspaceTaskId("tasks/0"), null);
  assert.equal(parseWorkspaceTaskId("other/42"), null);
});
