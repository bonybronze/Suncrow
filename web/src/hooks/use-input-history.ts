"use client";

import * as React from "react";

import {
  clearInputHistory,
  type InputHistoryStorage,
  loadInputHistory,
  rememberInputHistory,
  subscribeInputHistory,
} from "@/lib/input-history";
import type { MentionDraft } from "@/lib/types";

function browserStorage(): InputHistoryStorage | null {
  try {
    return typeof window === "undefined" ? null : window.localStorage;
  } catch {
    return null;
  }
}

// useInputHistory keeps one composer's recent inputs in localStorage so they survive
// reloads. The scope isolates histories: chat conversation / task session / worker
// session / side-question panel each remember their own last 10 inputs.
export function useInputHistory(scope: string | null | undefined) {
  const [entries, setEntries] = React.useState<MentionDraft[]>([]);

  React.useEffect(() => {
    if (!scope) {
      setEntries([]);
      return;
    }
    setEntries(loadInputHistory(browserStorage(), scope));
    return subscribeInputHistory(scope, setEntries);
  }, [scope]);

  const remember = React.useCallback(
    (draft: MentionDraft) => {
      if (!scope) return;
      rememberInputHistory(browserStorage(), scope, draft);
    },
    [scope],
  );

  const clear = React.useCallback(() => {
    if (!scope) return;
    clearInputHistory(browserStorage(), scope);
  }, [scope]);

  return { entries, remember, clear };
}

// rememberInputHistoryNow records an input outside the hook's own scope — used when a
// draft chat's first message creates a conversation, so the message also shows up in
// that conversation's history instead of only in the draft composer's.
export function rememberInputHistoryNow(scope: string | null | undefined, draft: MentionDraft): void {
  if (!scope) return;
  rememberInputHistory(browserStorage(), scope, draft);
}
