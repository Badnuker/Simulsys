import type { PluginTheme } from '@simulsys/plugin-bridge-sdk';

const LIGHT_TOKENS: Record<string, string> = {
  '--bg': '#f4f6f9',
  '--bg-elevated': '#eef2f7',
  '--surface': '#ffffff',
  '--surface-subtle': '#f8fafc',
  '--surface-hover': '#f1f5f9',
  '--border': '#dce3ed',
  '--border-strong': '#c2cedf',
  '--text': '#0f172a',
  '--text-muted': '#475569',
  '--text-soft': '#64748b',
  '--accent': '#2563eb',
  '--accent-hover': '#1d4ed8',
  '--accent-soft': '#eff6ff',
  '--accent-border': '#bfdbfe',
  '--ok': '#15803d',
  '--ok-bg': '#f0fdf4',
  '--ok-border': '#bbf7d0',
  '--warn': '#b45309',
  '--warn-bg': '#fffbeb',
  '--warn-border': '#fde68a',
  '--err': '#b91c1c',
  '--err-bg': '#fef2f2',
  '--err-border': '#fecaca',
  '--purple': '#6d28d9',
  '--purple-bg': '#f5f3ff',
  '--purple-border': '#ddd6fe',
  '--code-bg': '#0f172a',
  '--code-text': '#e2e8f0',
  '--radius': '8px',
  '--radius-sm': '5px',
  '--mono': "ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, 'Liberation Mono', monospace",
  '--sans': "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', sans-serif",
};

const DARK_TOKENS: Record<string, string> = {
  ...LIGHT_TOKENS,
  '--bg': '#0b101b',
  '--bg-elevated': '#111827',
  '--surface': '#151e2e',
  '--surface-subtle': '#1b263b',
  '--surface-hover': '#22304a',
  '--border': '#26344d',
  '--border-strong': '#374b6e',
  '--text': '#f1f5f9',
  '--text-muted': '#cbd5e1',
  '--text-soft': '#94a3b8',
  '--accent': '#60a5fa',
  '--accent-hover': '#3b82f6',
  '--accent-soft': 'rgba(59, 130, 246, 0.16)',
  '--accent-border': 'rgba(96, 165, 250, 0.35)',
  '--ok': '#4ade80',
  '--ok-bg': 'rgba(34, 197, 94, 0.14)',
  '--ok-border': 'rgba(74, 222, 128, 0.32)',
  '--warn': '#fbbf24',
  '--warn-bg': 'rgba(245, 158, 11, 0.14)',
  '--warn-border': 'rgba(251, 191, 36, 0.32)',
  '--err': '#f87171',
  '--err-bg': 'rgba(239, 68, 68, 0.16)',
  '--err-border': 'rgba(248, 113, 113, 0.36)',
  '--purple': '#c4b5fd',
  '--purple-bg': 'rgba(139, 92, 246, 0.16)',
  '--purple-border': 'rgba(196, 181, 253, 0.32)',
  '--code-bg': '#070b14',
  '--code-text': '#e2e8f0',
};

/** Returns the active Variant A design tokens map for injection into sandboxed plugin slots. */
export function resolvePluginThemeTokens(theme: PluginTheme): Record<string, string> {
  const base = theme === 'dark' ? { ...DARK_TOKENS } : { ...LIGHT_TOKENS };
  if (typeof window === 'undefined' || typeof getComputedStyle !== 'function') {
    return base;
  }
  const styles = getComputedStyle(document.documentElement);
  for (const key of Object.keys(base)) {
    const computed = styles.getPropertyValue(key).trim();
    if (computed) {
      base[key] = computed;
    }
  }
  return base;
}
