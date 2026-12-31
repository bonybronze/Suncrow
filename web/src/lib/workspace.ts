// Links into the workspace browser for a task's on-disk working directory.
// The physical layout (tasks/<taskID>/{main,i<intentID>,uploads}) is fixed by
// the runner; this module only mirrors it into navigable URLs.

const WORKSPACE_ROUTE = "/function/workspace";

// taskWorkspaceHref opens a task's workspace root, or a subdirectory of it.
export function taskWorkspaceHref(taskId: string, entry?: string): string {
  const base = `tasks/${taskId}`;
  const path = entry ? `${base}/${entry}` : base;
  return `${WORKSPACE_ROUTE}?path=${encodeURIComponent(path)}`;
}

// taskMainWorkspaceHref opens the directory shared by the main agent and planner.
export function taskMainWorkspaceHref(taskId: string): string {
  return taskWorkspaceHref(taskId, "main");
}

// taskIntentWorkspaceHref opens the working directory of one worker intent.
export function taskIntentWorkspaceHref(taskId: string, intentId: string | number): string {
  return taskWorkspaceHref(taskId, `i${intentId}`);
}

export function taskDetailHref(taskId: string): string {
  return `/function/tasks/detail?id=${encodeURIComponent(taskId)}`;
}

// parseWorkspaceTaskId returns the numeric task ID addressed by a workspace
// path ("tasks/42", "tasks/42/main", "tasks/42/i7"), or null for other paths.
export function parseWorkspaceTaskId(path: string): string | null {
  const parts = path.split("/").filter(Boolean);
  if (parts.length < 2 || parts[0] !== "tasks") return null;
  return /^[1-9]\d*$/.test(parts[1]) ? parts[1] : null;
}
