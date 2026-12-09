import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import { dictionaries, translate } from './index';

function collectSpaSourceText(): string {
  const i18nDir = path.dirname(fileURLToPath(import.meta.url));
  const spaSrcDir = path.resolve(i18nDir, '..');
  const chunks: string[] = [];

  const walk = (dir: string) => {
    for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
      const full = path.join(dir, entry.name);
      if (entry.isDirectory()) {
        if (path.normalize(full) === path.normalize(i18nDir)) continue;
        walk(full);
      } else if (
        /\.(ts|tsx)$/.test(entry.name) &&
        !/\.test\.(ts|tsx)$/.test(entry.name) &&
        !entry.name.endsWith('.d.ts')
      ) {
        chunks.push(fs.readFileSync(full, 'utf8'));
      }
    }
  };
  walk(spaSrcDir);
  return chunks.join('\n');
}

function flattenKeys(obj: Record<string, unknown>, prefix = ''): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(obj)) {
    const key = prefix ? `${prefix}.${k}` : k;
    if (v && typeof v === 'object' && !Array.isArray(v)) {
      Object.assign(out, flattenKeys(v as Record<string, unknown>, key));
    } else if (typeof v === 'string') {
      out[key] = v;
    }
  }
  return out;
}

const CJK_RE = /[\u4e00-\u9fff\u3400-\u4dbf]/;
// Detect mixed bilingual labels like "管理员 (Admin)" or "提交 / Submit" in zh-CN strings.
const MIXED_BILINGUAL_PAREN_RE = /[\u4e00-\u9fff]\s*[（(][A-Za-z][A-Za-z0-9\s-]{2,}[)）]/;
const MIXED_BILINGUAL_SLASH_RE = /[\u4e00-\u9fff]\s*\/\s*[A-Z][a-z]{2,}/;
// Cartoon / decorative emoji ranges prohibited in UI body/buttons/badges.
const CARTOON_EMOJI_RE = /[\u{1F300}-\u{1FAFF}\u{2600}-\u{26FF}\u{2700}-\u{27BF}]/u;

describe('i18n dictionaries', () => {
  const zhFlat = flattenKeys(dictionaries['zh-CN'] as unknown as Record<string, unknown>);
  const enFlat = flattenKeys(dictionaries['en-US'] as unknown as Record<string, unknown>);

  it('maintains 100% key parity between zh-CN and en-US with non-empty values', () => {
    const zhKeys = Object.keys(zhFlat).sort();
    const enKeys = Object.keys(enFlat).sort();

    expect(zhKeys.length).toBeGreaterThan(30);
    expect(zhKeys).toEqual(enKeys);

    for (const key of zhKeys) {
      expect(zhFlat[key].trim().length, `zh-CN key "${key}" must not be empty`).toBeGreaterThan(0);
      expect(enFlat[key].trim().length, `en-US key "${key}" must not be empty`).toBeGreaterThan(0);
    }
  });

  it('enforces pure monolingual labels in en-US (zero CJK characters)', () => {
    for (const [key, val] of Object.entries(enFlat)) {
      expect(CJK_RE.test(val), `en-US key "${key}" contains CJK characters: "${val}"`).toBe(false);
    }
  });

  it('enforces pure monolingual labels in zh-CN (no mixed bilingual labels)', () => {
    for (const [key, val] of Object.entries(zhFlat)) {
      expect(
        MIXED_BILINGUAL_PAREN_RE.test(val),
        `zh-CN key "${key}" has mixed bilingual parenthetical: "${val}"`,
      ).toBe(false);
      expect(
        MIXED_BILINGUAL_SLASH_RE.test(val),
        `zh-CN key "${key}" has mixed bilingual slash label: "${val}"`,
      ).toBe(false);
    }
  });

  it('contains zero cartoon emojis in any dictionary entry', () => {
    for (const [locale, flat] of [
      ['zh-CN', zhFlat],
      ['en-US', enFlat],
    ] as const) {
      for (const [key, val] of Object.entries(flat)) {
        expect(CARTOON_EMOJI_RE.test(val), `${locale} key "${key}" contains emoji: "${val}"`).toBe(false);
      }
    }
  });

  it('interpolates template variables cleanly', () => {
    expect(translate('zh-CN', 'auth.rateLimited', { seconds: 42 })).toContain('42');
    expect(translate('en-US', 'auth.rateLimited', { seconds: 42 })).toContain('42');
  });

  it('has no unused translation keys in web/spa/src', () => {
    const sourceText = collectSpaSourceText();
    // Prefixes constructed dynamically via template literals (e.g. t(`roles.${role}`)).
    const dynamicPrefixes = ['roles.', 'verdicts.', 'statuses.', 'profile.scopes.'];
    const unused = Object.keys(zhFlat).filter((key) => {
      if (dynamicPrefixes.some((prefix) => key.startsWith(prefix))) {
        return false;
      }
      return (
        !sourceText.includes(`'${key}'`) &&
        !sourceText.includes(`"${key}"`) &&
        !sourceText.includes(`\`${key}\``)
      );
    });
    expect(unused, `Unused i18n keys: ${unused.join(', ')}`).toEqual([]);
  });
});
