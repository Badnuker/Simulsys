import type { PluginTheme } from '@simulsys/plugin-bridge-sdk';

const LIGHT_TOKENS: Record<string, string> = {
  '--bg': '#fafafb',
  '--bg-elevated': '#f0f1f4',
  '--surface': '#ffffff',
  '--surface-subtle': '#f7f8fa',
  '--surface-hover': '#f1f3f7',
  '--border': '#e3e5ea',
  '--border-strong': '#cfd3db',
  '--text': '#182034',
  '--text-muted': '#495365',
  '--text-soft': '#667082',
  '--accent': '#355380',
  '--accent-hover': '#253e67',
  '--accent-soft': '#edf1f8',
  '--accent-border': '#cbd6e8',
  '--ok': '#137253',
  '--ok-bg': '#ecf8f2',
  '--ok-border': '#c5e7da',
  '--warn': '#93570e',
  '--warn-bg': '#fdf6e7',
  '--warn-border': '#f0ddb7',
  '--err': '#ad3547',
  '--err-bg': '#fdf0f1',
  '--err-border': '#f2cdd1',
  '--purple': '#685391',
  '--purple-bg': '#f5f1fb',
  '--purple-border': '#e3d9f3',
  '--code-bg': '#141d30',
  '--code-text': '#e9edf6',
  '--radius': '12px',
  '--radius-sm': '7px',
  '--mono': "ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, 'Liberation Mono', monospace",
  '--sans': "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', sans-serif",
};

const DARK_TOKENS: Record<string, string> = {
  ...LIGHT_TOKENS,
  '--bg': '#0e121c',
  '--bg-elevated': '#222937',
  '--surface': '#161c29',
  '--surface-subtle': '#1b2230',
  '--surface-hover': '#232c3d',
  '--border': '#2b3343',
  '--border-strong': '#414c60',
  '--text': '#f4f3ee',
  '--text-muted': '#c5cbd7',
  '--text-soft': '#9ca8bc',
  '--accent': '#aac6f2',
  '--accent-hover': '#c1d7f8',
  '--accent-soft': '#212f47',
  '--accent-border': '#364c6e',
  '--ok': '#83daba',
  '--ok-bg': '#142f2b',
  '--ok-border': '#265146',
  '--warn': '#ecc27e',
  '--warn-bg': '#352c21',
  '--warn-border': '#5a4529',
  '--err': '#f9a3ad',
  '--err-bg': '#3b222e',
  '--err-border': '#653341',
  '--purple': '#c7b8ea',
  '--purple-bg': '#2a263e',
  '--purple-border': '#463f64',
  '--code-bg': '#090e18',
  '--code-text': '#e9edf6',
};

/** Keep the plugin palette in sync even before the theme effect updates the document. */
export function resolvePluginThemeTokens(theme: PluginTheme): Record<string, string> {
  const base = theme === 'dark' ? { ...DARK_TOKENS } : { ...LIGHT_TOKENS };
  if (typeof window === 'undefined' || document.documentElement.dataset.theme !== theme) {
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
