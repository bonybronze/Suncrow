"use client";

import * as React from "react";

import { MailIcon, RefreshCwIcon, ShieldAlertIcon } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { TestMailboxConfig, TestMailboxConfigUpdate, TestMailboxProviderName } from "@/lib/types";

import { SettingsCardDescription } from "./settings-card-description";

const providerOptions: {
  value: TestMailboxProviderName;
  label: string;
  description: string;
}[] = [
  {
    value: "imap",
    label: "IMAP test domain",
    description: t(
      "Operator-owned catch-all domain fetched over IMAP. Most reliable; requires the account settings below.",
    ),
  },
  {
    value: "dropmail",
    label: "DropMail.me",
    description: t(
      "Free public provider without signup. Token creation can occasionally be blocked by captcha or rate limits.",
    ),
  },
  {
    value: "guerrilla",
    label: "Guerrilla Mail",
    description: t(
      "Free public provider without signup. Short retention; messages are typically removed after about one hour.",
    ),
  },
  {
    value: "maildrop",
    label: "Maildrop.cc",
    description: t("Free public inbox without signup. Anyone who knows the address may be able to read its messages."),
  },
];

type FormState = {
  providers: TestMailboxProviderName[];
  imap: {
    domain: string;
    host: string;
    port: string;
    tls: "tls" | "starttls" | "none";
    username: string;
    password: string;
    passwordSet: boolean;
    folder: string;
  };
};

function formFromConfig(config: TestMailboxConfig): FormState {
  return {
    providers: [...config.providers],
    imap: {
      domain: config.imap.domain,
      host: config.imap.host,
      port: String(config.imap.port || ""),
      tls: config.imap.tls,
      username: config.imap.username,
      password: "",
      passwordSet: config.imap.password_set,
      folder: config.imap.folder || "INBOX",
    },
  };
}

export function TestMailboxCard() {
  const [form, setForm] = React.useState<FormState | null>(null);
  const [saving, setSaving] = React.useState(false);
  const [loading, setLoading] = React.useState(true);
  const [clearSavedPassword, setClearSavedPassword] = React.useState(false);

  const apply = React.useCallback((config: TestMailboxConfig) => {
    setForm(formFromConfig(config));
    setClearSavedPassword(false);
  }, []);

  const refresh = React.useCallback(async () => {
    setLoading(true);
    try {
      apply(await api.testMailboxSettings());
    } catch (error) {
      toast.error(t("Failed to load test mailbox settings: {error}", { error: (error as Error).message }));
    } finally {
      setLoading(false);
    }
  }, [apply]);

  React.useEffect(() => {
    void refresh();
  }, [refresh]);

  const toggleProvider = (name: TestMailboxProviderName, enabled: boolean) => {
    setForm((current) => {
      if (!current) return current;
      const providers = enabled
        ? [...current.providers, name]
        : current.providers.filter((provider) => provider !== name);
      return { ...current, providers };
    });
  };

  const updateIMAP = (patch: Partial<FormState["imap"]>) => {
    setForm((current) => (current ? { ...current, imap: { ...current.imap, ...patch } } : current));
  };

  const save = async () => {
    if (!form || saving) return;
    const port = form.imap.port.trim() === "" ? 0 : Number(form.imap.port);
    if (!Number.isInteger(port) || port < 0 || port > 65535) {
      toast.error(t("IMAP port must be between 1 and 65535"));
      return;
    }
    const imapUpdate: NonNullable<TestMailboxConfigUpdate["imap"]> = {
      domain: form.imap.domain,
      host: form.imap.host,
      port,
      tls: form.imap.tls,
      username: form.imap.username,
      folder: form.imap.folder,
    };
    if (form.imap.password) {
      imapUpdate.password = form.imap.password;
    } else if (clearSavedPassword) {
      imapUpdate.password = "";
    }
    setSaving(true);
    try {
      const next = await api.setTestMailboxSettings({
        providers: form.providers,
        imap: imapUpdate,
      });
      apply(next);
      toast.success(t("Test mailbox settings saved"));
    } catch (error) {
      toast.error(t("Save failed: {error}", { error: (error as Error).message }));
    } finally {
      setSaving(false);
    }
  };

  const imapSelected = Boolean(form?.providers.includes("imap"));
  const portNumber = form?.imap.port.trim() === "" ? 0 : Number(form?.imap.port);
  const imapHasPassword = Boolean(form?.imap.password || (form?.imap.passwordSet && !clearSavedPassword));
  const imapComplete = Boolean(
    form?.imap.domain.trim() &&
      form?.imap.host.trim() &&
      form?.imap.username.trim() &&
      imapHasPassword &&
      Number.isInteger(portNumber) &&
      portNumber >= 0 &&
      portNumber <= 65535,
  );

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-base">
          <MailIcon className="size-4" />
          {t("Test mailbox")}
        </CardTitle>
        <SettingsCardDescription collapsible>
          {t(
            "Off by default. When at least one usable provider is enabled, the Worker receives mailbox_create / mailbox_list / mailbox_read for authorized registration, password-reset, invitation and email-OTP tests. Creation tries providers in fixed priority order and automatically falls back when one fails; mail already sent stays with the provider that created the address. Provider credentials and session state never enter the Worker.",
          )}
        </SettingsCardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-md bg-muted/50 px-3 py-2 text-xs">
          <span>
            {t("Priority: {order}", {
              order: "IMAP → DropMail.me → Guerrilla Mail → Maildrop.cc",
            })}
          </span>
          <Button variant="outline" size="sm" onClick={() => void refresh()} disabled={loading || saving}>
            <RefreshCwIcon data-icon="inline-start" className={loading ? "animate-spin" : undefined} />
            {t("Refresh")}
          </Button>
        </div>

        <div className="flex flex-col gap-2">
          {providerOptions.map((provider) => (
            <div key={provider.value} className="flex items-start justify-between gap-4 rounded-md border px-3 py-2.5">
              <div className="space-y-0.5">
                <Label htmlFor={`mailbox-provider-${provider.value}`} className="font-normal text-sm">
                  {t(provider.label)}
                </Label>
                <p className="text-muted-foreground text-xs">{provider.description}</p>
              </div>
              <Switch
                id={`mailbox-provider-${provider.value}`}
                checked={Boolean(form?.providers.includes(provider.value))}
                disabled={!form || saving}
                onCheckedChange={(checked) => toggleProvider(provider.value, checked)}
              />
            </div>
          ))}
        </div>

        <div className="flex gap-2 rounded-md border border-amber-500/30 bg-amber-500/5 px-3 py-2.5 text-xs">
          <ShieldAlertIcon className="mt-0.5 size-4 shrink-0 text-amber-600 dark:text-amber-400" />
          <p className="text-muted-foreground">
            {t(
              "DropMail, Guerrilla Mail and Maildrop are third-party disposable inboxes with limited retention and privacy. Maildrop addresses are public to anyone who knows them. Use them only for authorized, non-sensitive test identities; prefer a private IMAP catch-all domain for valuable flows.",
            )}
          </p>
        </div>

        <div className="space-y-3 border-t pt-4">
          <div className="space-y-1">
            <h3 className="font-medium text-sm">{t("IMAP catch-all configuration")}</h3>
            <p className="text-muted-foreground text-xs">
              {t(
                "Only used when IMAP is enabled. Addresses generated for a task are restricted to t<taskID>-<random>@<domain> and recipient headers are checked exactly.",
              )}
            </p>
          </div>
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="space-y-1.5">
              <Label htmlFor="test-mailbox-domain">{t("Test domain")}</Label>
              <Input
                id="test-mailbox-domain"
                placeholder="t.example.com"
                value={form?.imap.domain ?? ""}
                disabled={!form || saving}
                onChange={(event) => updateIMAP({ domain: event.target.value })}
              />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="test-mailbox-host">{t("IMAP host")}</Label>
              <Input
                id="test-mailbox-host"
                placeholder="imap.example.com"
                value={form?.imap.host ?? ""}
                disabled={!form || saving}
                onChange={(event) => updateIMAP({ host: event.target.value })}
              />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="test-mailbox-port">{t("Port")}</Label>
              <Input
                id="test-mailbox-port"
                type="number"
                min={1}
                max={65535}
                placeholder="993"
                value={form?.imap.port ?? ""}
                disabled={!form || saving}
                onChange={(event) => updateIMAP({ port: event.target.value })}
              />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="test-mailbox-tls">{t("TLS mode")}</Label>
              <Select
                value={form?.imap.tls ?? "tls"}
                disabled={!form || saving}
                onValueChange={(value) => updateIMAP({ tls: value as FormState["imap"]["tls"] })}
              >
                <SelectTrigger id="test-mailbox-tls">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="tls">{t("TLS (normally port 993)")}</SelectItem>
                  <SelectItem value="starttls">{t("STARTTLS (normally port 143)")}</SelectItem>
                  <SelectItem value="none">{t("None (trusted internal network only)")}</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="test-mailbox-user">{t("Catch-all username")}</Label>
              <Input
                id="test-mailbox-user"
                autoComplete="username"
                placeholder="catchall@example.com"
                value={form?.imap.username ?? ""}
                disabled={!form || saving}
                onChange={(event) => updateIMAP({ username: event.target.value })}
              />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="test-mailbox-folder">{t("Folder")}</Label>
              <Input
                id="test-mailbox-folder"
                placeholder="INBOX"
                value={form?.imap.folder ?? ""}
                disabled={!form || saving}
                onChange={(event) => updateIMAP({ folder: event.target.value })}
              />
            </div>
            <div className="space-y-1.5 sm:col-span-2">
              <Label htmlFor="test-mailbox-password">{t("IMAP password")}</Label>
              <Input
                id="test-mailbox-password"
                type="password"
                autoComplete="new-password"
                placeholder={form?.imap.passwordSet ? t("Stored — leave blank to keep") : t("Enter password")}
                value={form?.imap.password ?? ""}
                disabled={!form || saving}
                onChange={(event) => {
                  setClearSavedPassword(false);
                  updateIMAP({ password: event.target.value });
                }}
              />
              {form?.imap.passwordSet && !form.imap.password ? (
                <label className="flex w-fit items-center gap-2 text-muted-foreground text-xs">
                  <Checkbox
                    checked={clearSavedPassword}
                    disabled={saving}
                    onCheckedChange={(checked) => setClearSavedPassword(checked === true)}
                  />
                  {t("Clear stored password")}
                </label>
              ) : null}
            </div>
          </div>
          {imapSelected && !imapComplete ? (
            <p className="text-amber-600 text-xs dark:text-amber-400" role="status">
              {t(
                "IMAP is selected but not usable yet. Complete the domain, host, username, password and port fields before saving, or leave another provider enabled for fallback.",
              )}
            </p>
          ) : null}
        </div>

        <div className="flex justify-end">
          <Button onClick={() => void save()} disabled={!form || saving}>
            {t("Save")}
          </Button>
        </div>
      </CardContent>
    </Card>
  );
}
