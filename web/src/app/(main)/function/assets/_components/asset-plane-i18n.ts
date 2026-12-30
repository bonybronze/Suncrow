import { locale, t } from "@/i18n";

export function planeText(zh: string, en: string): string {
  if (locale === "zh-CN") return zh;
  // The English text doubles as the dictionary key: locales that already cover
  // the string get their translation, the rest keep the English fallback.
  return t(en);
}
