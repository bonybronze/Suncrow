"use client";

import * as React from "react";

import { HistoryIcon, Trash2Icon } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { t } from "@/i18n";
import { mentionDraftPlainText } from "@/lib/chat-mentions";
import type { MentionDraft } from "@/lib/types";
import { cn } from "@/lib/utils";

// InputHistoryButton opens the recent-inputs menu of one composer. It stays hidden
// until the composer has at least one remembered input.
export function InputHistoryButton({
  entries,
  onPick,
  onClear,
  disabled,
  size = "icon-xs",
  className,
}: {
  entries: readonly MentionDraft[];
  onPick: (draft: MentionDraft) => void;
  onClear?: () => void;
  disabled?: boolean;
  size?: "icon-xs" | "icon-sm" | "icon";
  className?: string;
}) {
  const [open, setOpen] = React.useState(false);
  const triggerRef = React.useRef<HTMLButtonElement>(null);

  // Picking an entry closes the popover; put focus back into the composer so the
  // recalled text can be edited or sent right away.
  const focusComposer = React.useCallback(() => {
    const root = triggerRef.current?.closest("[data-composer-root]");
    const control = root?.querySelector<HTMLElement>('[contenteditable="true"]');
    requestAnimationFrame(() => control?.focus());
  }, []);

  if (entries.length === 0) return null;

  const recentFirst = [...entries].reverse();

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button
          ref={triggerRef}
          type="button"
          variant="ghost"
          size={size}
          disabled={disabled}
          className={cn("text-muted-foreground hover:text-foreground shrink-0", className)}
          title={t("Recent inputs")}
          aria-label={t("Recent inputs")}
        >
          <HistoryIcon />
        </Button>
      </PopoverTrigger>
      <PopoverContent
        side="top"
        align="end"
        className="w-[min(24rem,calc(100vw-2rem))] gap-0 p-1"
        onOpenAutoFocus={(event) => event.preventDefault()}
        onCloseAutoFocus={(event) => event.preventDefault()}
      >
        <div className="flex items-center justify-between gap-2 px-2 py-1.5">
          <span className="text-muted-foreground inline-flex items-center gap-1.5 font-medium text-xs">
            <HistoryIcon className="size-3.5 shrink-0" aria-hidden="true" />
            {t("Recent inputs")}
          </span>
          {onClear && (
            <button
              type="button"
              className="text-muted-foreground hover:text-foreground focus-visible:ring-ring inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-xs transition-colors focus-visible:ring-2 focus-visible:outline-none"
              onClick={() => {
                onClear();
                setOpen(false);
                focusComposer();
              }}
            >
              <Trash2Icon className="size-3" aria-hidden="true" />
              {t("Clear history")}
            </button>
          )}
        </div>
        <div className="scrollbar-soft max-h-72 overflow-y-auto" role="listbox" aria-label={t("Recent inputs")}>
          {recentFirst.map((draft, index) => {
            const text = mentionDraftPlainText(draft).replace(/\s+/g, " ").trim();
            return (
              <button
                key={`${index}:${text}`}
                type="button"
                role="option"
                aria-selected={false}
                className="hover:bg-muted focus-visible:ring-ring flex w-full items-start rounded-md px-2 py-1.5 text-left text-xs transition-colors focus-visible:ring-2 focus-visible:outline-none"
                title={text}
                onClick={() => {
                  setOpen(false);
                  onPick(draft);
                  focusComposer();
                }}
              >
                <span className="text-foreground line-clamp-2 min-w-0 flex-1 break-words [overflow-wrap:anywhere]">
                  {text}
                </span>
              </button>
            );
          })}
        </div>
        <p className="text-muted-foreground border-t px-2 pt-1.5 pb-1 text-[11px]">
          {t("Press ↑ in an empty input to recall")}
        </p>
      </PopoverContent>
    </Popover>
  );
}
