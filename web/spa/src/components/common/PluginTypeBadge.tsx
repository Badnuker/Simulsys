import type { PluginIconKind, PluginPresentation } from '../../utils/pluginPresentation';

export function PluginTypeIcon({
  kind,
  size = 14,
}: {
  kind: PluginIconKind;
  size?: number;
}) {
  if (kind === 'objective') {
    return (
      <svg
        width={size}
        height={size}
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.6"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
        style={{ flexShrink: 0 }}
      >
        <circle cx="8" cy="8" r="6.25" />
        <path d="M5.4 8.2 7.1 9.9 10.8 6.2" />
      </svg>
    );
  }

  if (kind === 'coding') {
    return (
      <svg
        width={size}
        height={size}
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.6"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
        style={{ flexShrink: 0 }}
      >
        <path d="M5.5 4.5 2 8l3.5 3.5" />
        <path d="M10.5 4.5 14 8l-3.5 3.5" />
        <path d="M9 3.2 7 12.8" />
      </svg>
    );
  }

  if (kind === 'short_answer') {
    return (
      <svg
        width={size}
        height={size}
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.6"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
        style={{ flexShrink: 0 }}
      >
        <path d="M3 4h10" />
        <path d="M3 8h7" />
        <path d="M3 12h5" />
        <path d="m11.5 9.5 2 2-2.5 2.5H9v-2l2.5-2.5Z" />
      </svg>
    );
  }

  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.6"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      style={{ flexShrink: 0 }}
    >
      <path d="M8 2.2 13.2 5.2v5.6L8 13.8 2.8 10.8V5.2L8 2.2Z" />
      <path d="M2.8 5.2 8 8.2l5.2-3" />
      <path d="M8 8.2v5.6" />
    </svg>
  );
}

export function PluginTypeBadge({
  presentation,
  compact = false,
}: {
  presentation: Pick<PluginPresentation, 'badgeClass' | 'iconKind' | 'label'>;
  compact?: boolean;
}) {
  return (
    <span
      className={presentation.badgeClass}
      style={compact ? { padding: '2px 7px', fontSize: '11.5px' } : undefined}
    >
      <PluginTypeIcon kind={presentation.iconKind} size={compact ? 12 : 13} />
      <span>{presentation.label}</span>
    </span>
  );
}
