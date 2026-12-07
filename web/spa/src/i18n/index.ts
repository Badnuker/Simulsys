import { enUS } from './en-US';
import { type TranslationDictionary, zhCN } from './zh-CN';

export type Locale = 'zh-CN' | 'en-US';

export const DEFAULT_LOCALE: Locale = 'zh-CN';

export const dictionaries: Record<Locale, TranslationDictionary> = {
  'zh-CN': zhCN,
  'en-US': enUS,
};

type NestedKeyOf<T> = {
  [K in keyof T & string]: T[K] extends string ? K : `${K}.${NestedKeyOf<T[K]>}`;
}[keyof T & string];

export type TranslationKey = NestedKeyOf<TranslationDictionary>;

export function translate(
  locale: Locale,
  key: TranslationKey,
  params?: Record<string, string | number>,
): string {
  const parts = key.split('.');
  let current: unknown = dictionaries[locale];
  for (const part of parts) {
    if (current && typeof current === 'object' && part in (current as Record<string, unknown>)) {
      current = (current as Record<string, unknown>)[part];
    } else {
      return key;
    }
  }
  if (typeof current !== 'string') {
    return key;
  }
  if (!params) {
    return current;
  }
  return current.replace(/\{(\w+)\}/g, (_match, name: string) =>
    params[name] !== undefined ? String(params[name]) : `{${name}}`,
  );
}
