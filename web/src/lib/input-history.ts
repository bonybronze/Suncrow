import { mentionDraftHasContent, normalizeMentionDraft, serializeMentionDraft } from "@/lib/chat-mentions";
import type { MentionDraft } from "@/lib/types";

// Per-composer input history. Entries are ordered oldest → newest and capped at the
// last INPUT_HISTORY_LIMIT inputs; localStorage keeps them across reloads.
export const INPUT_HISTORY_LIMIT = 10;
export const INPUT_HISTORY_KEY_PREFIX = "suncrow.input-history.v1:";

export interface InputHistoryStorage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem?(key: string): void;
}

type InputHistoryListener = (entries: MentionDraft[]) => void;

// Same-tab subscribers (one scope per composer history). The browser "storage" event
// only fires in other tabs, so remember/clear must notify our own listeners directly.
const listeners = new Map<string, Set<InputHistoryListener>>();

export function inputHistoryStorageKey(scope: string): string {
  return `${INPUT_HISTORY_KEY_PREFIX}${scope}`;
}

function normalizeEntries(raw: unknown): MentionDraft[] {
  if (!Array.isArray(raw)) return [];
  let entries: { serialized: string; draft: MentionDraft }[] = [];
  for (const item of raw) {
    if (!item || typeof item !== "object") continue;
    const draft = normalizeMentionDraft(item as Partial<MentionDraft>);
    if (!mentionDraftHasContent(draft)) continue;
    const serialized = serializeMentionDraft(draft);
    // Duplicate input: keep only the most recent occurrence.
    entries = entries.filter((entry) => entry.serialized !== serialized);
    entries.push({ serialized, draft });
  }
  return entries.slice(-INPUT_HISTORY_LIMIT).map((entry) => entry.draft);
}

export function loadInputHistory(storage: InputHistoryStorage | null | undefined, scope: string): MentionDraft[] {
  if (!storage || !scope) return [];
  try {
    const raw = storage.getItem(inputHistoryStorageKey(scope));
    if (!raw) return [];
    return normalizeEntries(JSON.parse(raw) as unknown);
  } catch {
    return [];
  }
}

export function rememberInputHistory(
  storage: InputHistoryStorage | null | undefined,
  scope: string,
  draft: MentionDraft,
): MentionDraft[] {
  if (!scope) return [];
  const normalized = normalizeMentionDraft(draft);
  const existing = loadInputHistory(storage, scope);
  if (!mentionDraftHasContent(normalized)) return existing;
  const serialized = serializeMentionDraft(normalized);
  const next = [...existing.filter((entry) => serializeMentionDraft(entry) !== serialized), normalized].slice(
    -INPUT_HISTORY_LIMIT,
  );
  if (storage) {
    try {
      storage.setItem(inputHistoryStorageKey(scope), JSON.stringify(next));
    } catch {
      // Storage blocked or full: the in-memory list still works for this tab.
    }
  }
  notifyInputHistory(scope, next);
  return next;
}

export function clearInputHistory(storage: InputHistoryStorage | null | undefined, scope: string): void {
  if (!scope) return;
  if (storage) {
    try {
      storage.removeItem?.(inputHistoryStorageKey(scope));
    } catch {
      // Storage blocked: nothing to remove.
    }
  }
  notifyInputHistory(scope, []);
}

export function subscribeInputHistory(scope: string, listener: InputHistoryListener): () => void {
  const set = listeners.get(scope) ?? new Set<InputHistoryListener>();
  set.add(listener);
  listeners.set(scope, set);
  return () => {
    set.delete(listener);
    if (set.size === 0) listeners.delete(scope);
  };
}

function notifyInputHistory(scope: string, entries: MentionDraft[]): void {
  for (const listener of listeners.get(scope) ?? []) listener(entries);
}
