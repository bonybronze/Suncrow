"use client";

import * as React from "react";

import Link from "next/link";

import {
  ArrowLeftIcon,
  CloudIcon,
  DownloadIcon,
  FileIcon,
  FolderIcon,
  FolderOpenIcon,
  FolderPlusIcon,
  HardDriveIcon,
  SaveIcon,
  Trash2Icon,
  UploadIcon,
} from "lucide-react";
import { toast } from "sonner";

import { PageHeader } from "@/components/page-header";
import { RefreshButton } from "@/components/refresh-button";
import { StatusBadge } from "@/components/status-badge";
import { TABLE_PAGE_SIZE_OPTIONS, TablePagination } from "@/components/table-pagination";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import { Sheet, SheetContent, SheetFooter, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Textarea } from "@/components/ui/textarea";
import { useClientPagination } from "@/hooks/use-client-pagination";
import { useQueryState } from "@/hooks/use-query-state";
import { t } from "@/i18n";
import { ApiError, api } from "@/lib/api";
import { formatBytes, formatShortDateTime } from "@/lib/format";
import type { WorkspaceContext, WorkspaceEntry } from "@/lib/types";
import { cn } from "@/lib/utils";
import { parseWorkspaceTaskId, taskDetailHref } from "@/lib/workspace";

import { initialWorkspacePageState, workspacePageReducer } from "./_state/workspace-page.reducer";

export default function WorkspacePage() {
  const [urlPath, setUrlPath] = useQueryState("path", "");
  const [state, dispatch] = React.useReducer(workspacePageReducer, urlPath, (initialPath) => ({
    ...initialWorkspacePageState,
    path: initialPath,
  }));
  React.useEffect(() => {
    dispatch({ type: "pathChanged", path: urlPath });
  }, [urlPath]);
  const path = urlPath;
  const navigateTo = React.useCallback(
    (nextPath: string) => {
      setUrlPath(nextPath);
      dispatch({ type: "pathChanged", path: nextPath });
    },
    [setUrlPath],
  );
  const { list } = state;
  const { items: entries } = list;
  const entriesPagination = useClientPagination(entries, path);
  // Counts as loading until the first listing settles (the list starts out idle).
  const loading = list.loading || !list.loaded;
  const { editor: edit, mkdir } = state;
  const uploadRef = React.useRef<HTMLInputElement>(null);
  // Task / intent metadata for the directory being browsed. Both are keyed by
  // the path they were loaded for so a previous directory's labels never leak
  // into the next one while its listing is still in flight.
  const [context, setContext] = React.useState<{ path: string; value: WorkspaceContext | null } | null>(null);
  const [blocked, setBlocked] = React.useState<{ path: string; kind: "remote" | "missing" } | null>(null);
  const currentContext = context?.path === path ? context.value : null;
  const blockedKind = blocked?.path === path ? blocked.kind : null;
  const taskId = parseWorkspaceTaskId(path);

  const loadSequence = React.useRef(0);
  const load = React.useCallback((p: string) => {
    const sequence = ++loadSequence.current;
    dispatch({ type: "list/loadStarted" });
    api
      .workspaceList(p)
      .then((r) => {
        if (sequence !== loadSequence.current) return;
        setContext({ path: p, value: r.context ?? null });
        setBlocked(null);
        dispatch({ type: "directoryLoaded", path: r.path, entries: r.entries });
      })
      .catch((e) => {
        if (sequence !== loadSequence.current) return;
        setContext({ path: p, value: null });
        if (e instanceof ApiError && e.code === "workspace_remote") {
          setBlocked({ path: p, kind: "remote" });
          dispatch({ type: "list/cleared" });
          return;
        }
        if (e instanceof ApiError && e.status === 404 && parseWorkspaceTaskId(p)) {
          setBlocked({ path: p, kind: "missing" });
          dispatch({ type: "list/cleared" });
          return;
        }
        toast.error(t("Failed to read directory: {error}", { error: (e as Error).message }));
      })
      .finally(() => {
        if (sequence === loadSequence.current) dispatch({ type: "list/loadFinished" });
      });
  }, []);

  React.useEffect(() => {
    load(path);
    return () => {
      loadSequence.current++;
    };
  }, [load, path]);

  const crumbs = React.useMemo(() => {
    const parts = path ? path.split("/") : [];
    const acc: { name: string; path: string }[] = [{ name: t("Workspace"), path: "" }];
    let cur = "";
    parts.forEach((part, index) => {
      cur = cur ? `${cur}/${part}` : part;
      acc.push({ name: workspaceCrumbLabel(part, index, currentContext), path: cur });
    });
    return acc;
  }, [path, currentContext]);

  const taskRef = currentContext?.task;
  const taskTitle = taskRef?.title?.trim() || (taskId ? t("Task #{id}", { id: taskId }) : "");

  const openFile = (e: WorkspaceEntry) => {
    api
      .workspaceRead(e.path)
      .then((f) => dispatch({ type: "fileOpened", file: f }))
      .catch((err) => toast.error(t("Failed to open file: {error}", { error: (err as Error).message })));
  };

  const saveFile = () => {
    if (!edit) return;
    dispatch({ type: "saveStarted" });
    api
      .workspaceWrite(edit.file.path, edit.content)
      .then(() => {
        toast.success(t("Saved"));
        dispatch({ type: "saveSucceeded" });
        load(path);
      })
      .catch((err) => {
        toast.error(t("Save failed: {error}", { error: (err as Error).message }));
        dispatch({ type: "saveFailed" });
      });
  };

  const del = (e: WorkspaceEntry) => {
    const question = e.dir
      ? t('Confirm deleting directory "{name}"? (including everything inside)', { name: e.name })
      : t('Confirm deleting file "{name}"?', { name: e.name });
    if (!window.confirm(question)) return;
    api
      .workspaceDelete(e.path)
      .then(() => {
        toast.success(t("Deleted"));
        load(path);
      })
      .catch((err) => toast.error(t("Delete failed: {error}", { error: (err as Error).message })));
  };

  const doUpload = (files: FileList | null) => {
    if (!files || files.length === 0) return;
    api
      .workspaceUpload(path, Array.from(files))
      .then((r) => {
        toast.success(t("Uploaded {count} files", { count: r.uploaded }));
        load(path);
      })
      .catch((err) => toast.error(t("Upload failed: {error}", { error: (err as Error).message })))
      .finally(() => {
        if (uploadRef.current) uploadRef.current.value = "";
      });
  };

  const doMkdir = () => {
    const name = mkdir.name.trim();
    if (!name) return;
    const target = path ? `${path}/${name}` : name;
    api
      .workspaceMkdir(target)
      .then(() => {
        toast.success(t("Directory created"));
        dispatch({ type: "directoryCreated" });
        load(path);
      })
      .catch((err) => toast.error(t("Create failed: {error}", { error: (err as Error).message })));
  };

  // Remote or never-materialised task directories replace the listing with an
  // explanatory empty state instead of an error toast.
  let blockedView: React.ReactNode = null;
  if (blockedKind === "remote") {
    blockedView = (
      <Empty className="flex-1">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <CloudIcon />
          </EmptyMedia>
          <EmptyTitle>{t("Remote worker workspace")}</EmptyTitle>
          <EmptyDescription>
            {t("Workspace files are stored on a remote worker and cannot be browsed here.")}
          </EmptyDescription>
        </EmptyHeader>
      </Empty>
    );
  } else if (blockedKind === "missing") {
    blockedView = (
      <Empty className="flex-1">
        <EmptyHeader>
          <EmptyMedia variant="icon">
            <FolderOpenIcon />
          </EmptyMedia>
          <EmptyTitle>{t("No workspace files yet")}</EmptyTitle>
          <EmptyDescription>
            {t("This task may not have run yet, or its workspace has been archived.")}
          </EmptyDescription>
        </EmptyHeader>
      </Empty>
    );
  }

  return (
    <div className="flex h-full min-h-0 flex-col gap-4">
      <PageHeader title={t("Workspace")} description={t("Browse, upload, and manage files in the shared workspace.")} />
      {taskId && (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2 rounded-lg border bg-card px-3 py-2.5">
          <div className="flex min-w-0 flex-1 items-center gap-2">
            <FolderOpenIcon className="text-primary size-4 shrink-0" />
            <span className="min-w-0 max-w-[28rem] truncate text-sm font-medium" title={taskTitle}>
              {taskTitle}
            </span>
            <code className="shrink-0 rounded bg-muted px-1.5 py-0.5 font-mono text-xs text-muted-foreground">
              #{taskId}
            </code>
            {taskRef?.state && <StatusBadge domain="task" value={taskRef.state} dot />}
          </div>
          <Button variant="outline" size="sm" asChild>
            <Link href={taskDetailHref(taskId)}>
              <ArrowLeftIcon data-icon="inline-start" />
              {t("Back to task")}
            </Link>
          </Button>
        </div>
      )}
      {/* Header: breadcrumb + actions */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex min-w-0 items-center gap-1 text-sm">
          <HardDriveIcon className="text-muted-foreground mr-1 size-4 shrink-0" />
          {crumbs.map((c, i) => (
            <React.Fragment key={c.path}>
              {i > 0 && <span className="text-muted-foreground">/</span>}
              <button
                type="button"
                onClick={() => navigateTo(c.path)}
                className={cn(
                  "max-w-[160px] truncate rounded px-1.5 py-0.5 hover:bg-accent",
                  i === crumbs.length - 1 ? "text-foreground font-medium" : "text-muted-foreground",
                )}
              >
                {c.name}
              </button>
            </React.Fragment>
          ))}
        </div>
        <div className="flex items-center gap-2">
          {blockedKind === null && (
            <>
              <Button variant="outline" size="sm" onClick={() => dispatch({ type: "mkdirOpenChanged", open: true })}>
                <FolderPlusIcon /> {t("New folder")}
              </Button>
              <Button variant="outline" size="sm" onClick={() => uploadRef.current?.click()}>
                <UploadIcon /> {t("Upload")}
              </Button>
            </>
          )}
          <RefreshButton busy={loading} onClick={() => load(path)} />
          <input ref={uploadRef} type="file" multiple className="hidden" onChange={(e) => doUpload(e.target.files)} />
        </div>
      </div>

      <Card className="flex min-h-0 flex-1 flex-col overflow-hidden py-0">
        <CardContent className="flex min-h-0 flex-1 flex-col p-0">
          {blockedView}
          {blockedView === null && (
            <div className="scrollbar-soft min-h-0 flex-1 overflow-auto [&>[data-slot=table-container]]:overflow-visible">
              <Table>
                <TableHeader className="sticky top-0 z-10 bg-card">
                  <TableRow>
                    <TableHead>{t("Name")}</TableHead>
                    <TableHead className="w-28 text-right">{t("Size")}</TableHead>
                    <TableHead className="w-40">{t("Modified")}</TableHead>
                    <TableHead className="w-24 text-right">{t("Actions")}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {entries.length === 0 && (
                    <TableRow>
                      <TableCell colSpan={4} className="text-muted-foreground py-10 text-center text-sm">
                        {loading ? t("Loading…") : t("Empty directory")}
                      </TableCell>
                    </TableRow>
                  )}
                  {entriesPagination.pageItems.map((e) => (
                    <TableRow key={e.path}>
                      <TableCell>
                        <button
                          type="button"
                          onClick={() => (e.dir ? navigateTo(e.path) : openFile(e))}
                          className="flex min-w-0 items-center gap-2 text-left hover:underline"
                        >
                          {e.dir ? (
                            <FolderIcon className="size-4 shrink-0 text-blue-500" />
                          ) : (
                            <FileIcon className="text-muted-foreground size-4 shrink-0" />
                          )}
                          <WorkspaceEntryLabel entry={e} />
                        </button>
                      </TableCell>
                      <TableCell className="text-muted-foreground text-right font-mono text-xs">
                        {e.dir ? "—" : formatBytes(e.size)}
                      </TableCell>
                      <TableCell className="text-muted-foreground text-xs">
                        {formatShortDateTime(e.mtime, { year: true, seconds: false })}
                      </TableCell>
                      <TableCell>
                        <div className="flex items-center justify-end gap-1">
                          {!e.dir && (
                            <Button
                              variant="ghost"
                              size="icon"
                              className="size-7"
                              title={t("Download")}
                              onClick={() =>
                                api
                                  .workspaceDownload(e.path)
                                  .catch((err) =>
                                    toast.error(t("Download failed: {error}", { error: (err as Error).message })),
                                  )
                              }
                            >
                              <DownloadIcon className="size-3.5" />
                            </Button>
                          )}
                          <Button
                            variant="ghost"
                            size="icon"
                            className="text-destructive size-7"
                            title={t("Delete")}
                            onClick={() => del(e)}
                          >
                            <Trash2Icon className="size-3.5" />
                          </Button>
                        </div>
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
          )}
        </CardContent>
        {blockedKind === null && (
          <TablePagination
            page={entriesPagination.page}
            pageSize={entriesPagination.pageSize}
            total={entriesPagination.total}
            pageSizeOptions={TABLE_PAGE_SIZE_OPTIONS}
            onPageChange={entriesPagination.setPage}
            onPageSizeChange={entriesPagination.onPageSizeChange}
          />
        )}
      </Card>

      {/* File view / edit */}
      <Sheet open={edit !== null} onOpenChange={(o) => !o && dispatch({ type: "editorClosed" })}>
        <SheetContent side="right" className="flex w-full flex-col gap-0 p-0 sm:max-w-2xl">
          {edit && (
            <>
              <SheetHeader className="border-b p-4">
                <SheetTitle className="flex items-center gap-2 truncate font-mono text-sm">
                  <FileIcon className="size-4 shrink-0" />
                  <span className="truncate" title={edit.file.path}>
                    {edit.file.path}
                  </span>
                </SheetTitle>
                <span className="text-muted-foreground text-xs">{formatBytes(edit.file.size)}</span>
              </SheetHeader>

              {edit.file.binary || edit.file.too_large ? (
                <div className="flex flex-1 flex-col items-center justify-center gap-3 p-8 text-center">
                  <p className="text-muted-foreground text-sm">
                    {edit.file.too_large
                      ? t("File too large for online preview/editing.")
                      : t("Binary file; online preview/editing is not supported.")}
                  </p>
                  <Button variant="outline" onClick={() => api.workspaceDownload(edit.file.path)}>
                    <DownloadIcon /> {t("Download file")}
                  </Button>
                </div>
              ) : (
                <>
                  <div className="min-h-0 flex-1 p-3">
                    <Textarea
                      value={edit.content}
                      onChange={(ev) => dispatch({ type: "editorContentChanged", content: ev.target.value })}
                      spellCheck={false}
                      className="h-full min-h-[50vh] resize-none font-mono text-xs leading-relaxed"
                    />
                  </div>
                  <SheetFooter className="flex-row items-center justify-between border-t p-3">
                    <span className="text-muted-foreground text-xs">
                      {edit.dirty ? t("Unsaved changes") : t("In sync")}
                    </span>
                    <div className="flex gap-2">
                      <Button variant="outline" onClick={() => api.workspaceDownload(edit.file.path)}>
                        <DownloadIcon /> {t("Download")}
                      </Button>
                      <Button onClick={saveFile} disabled={!edit.dirty || edit.saving}>
                        <SaveIcon /> {edit.saving ? t("Saving…") : t("Save")}
                      </Button>
                    </div>
                  </SheetFooter>
                </>
              )}
            </>
          )}
        </SheetContent>
      </Sheet>

      {/* New folder */}
      <Dialog open={mkdir.open} onOpenChange={(open) => dispatch({ type: "mkdirOpenChanged", open })}>
        <DialogContent className="sm:max-w-sm">
          <DialogHeader>
            <DialogTitle>{t("New folder")}</DialogTitle>
          </DialogHeader>
          <Input
            autoFocus
            value={mkdir.name}
            onChange={(e) => dispatch({ type: "mkdirNameChanged", name: e.target.value })}
            onKeyDown={(e) => e.key === "Enter" && doMkdir()}
            placeholder={t("Folder name")}
          />
          <DialogFooter>
            <Button variant="outline" onClick={() => dispatch({ type: "mkdirOpenChanged", open: false })}>
              {t("Cancel")}
            </Button>
            <Button onClick={doMkdir} disabled={!mkdir.name.trim()}>
              {t("Create")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}

// intentDirID turns an "i37" worker directory name into its intent ID.
function intentDirID(name: string): string | null {
  return /^i[1-9]\d*$/.test(name) ? name.slice(1) : null;
}

// workspaceCrumbLabel names one path segment: tasks/ is "Task workspaces", the
// next segment is the task title, then the per-run directory. Anything deeper
// keeps its physical name.
function workspaceCrumbLabel(part: string, index: number, context: WorkspaceContext | null): string {
  if (index === 0 && part === "tasks") return t("Task workspaces");
  if (index === 1) return context?.task?.title?.trim() || t("Task #{id}", { id: part });
  if (index === 2) {
    if (part === "main") return t("Main agent / Planner");
    if (part === "uploads") return t("Task attachments");
    const intentId = intentDirID(part);
    if (intentId) {
      const run = context?.run;
      if (run?.kind === "task_intent" && run.id === intentId && run.title?.trim()) return run.title.trim();
      return t("Worker #{id}", { id: intentId });
    }
  }
  return part;
}

// WorkspaceEntryLabel renders a directory row, replacing bare task/worker IDs
// with the task or intent they belong to whenever the server supplied metadata.
function WorkspaceEntryLabel({ entry }: { entry: WorkspaceEntry }) {
  const ref = entry.ref;
  if (ref?.kind === "task_main") {
    return (
      <span className="flex min-w-0 flex-col">
        <span className="truncate text-sm font-medium">{t("Main agent / Planner")}</span>
        <span className="flex min-w-0 items-center gap-1.5 text-xs text-muted-foreground">
          <span className="font-mono">{entry.name}</span>
          <span className="truncate">{t("Shared working directory")}</span>
        </span>
      </span>
    );
  }
  if (ref?.kind === "task_uploads") {
    return (
      <span className="flex min-w-0 flex-col">
        <span className="truncate text-sm font-medium">{t("Task attachments")}</span>
        <span className="truncate font-mono text-xs text-muted-foreground">{entry.name}</span>
      </span>
    );
  }
  if (ref?.kind === "task") {
    const id = ref.id ?? entry.name;
    return (
      <span className="flex min-w-0 flex-col gap-0.5">
        <span className="truncate text-sm font-medium">{ref.title?.trim() || t("Task #{id}", { id })}</span>
        <span className="flex min-w-0 items-center gap-1.5 text-xs text-muted-foreground">
          <span className="shrink-0 font-mono">#{id}</span>
          {ref.state && <StatusBadge domain="task" value={ref.state} dot />}
        </span>
      </span>
    );
  }
  if (ref?.kind === "task_intent") {
    const id = ref.id ?? entry.name;
    return (
      <span className="flex min-w-0 flex-col gap-0.5">
        <span className="truncate text-sm font-medium">{ref.title?.trim() || t("Worker #{id}", { id })}</span>
        <span className="flex min-w-0 items-center gap-1.5 text-xs text-muted-foreground">
          <span className="shrink-0 font-mono">#{id}</span>
          {ref.state && <StatusBadge domain="intent" value={ref.state} dot />}
        </span>
      </span>
    );
  }
  return <span className="truncate font-mono text-sm">{entry.name}</span>;
}
