import { useRef } from 'react';

interface Props {
  label: string;
  width: number;
  min?: number;
  max?: number;
  onChange: (width: number, persist: boolean) => void;
  onReset?: () => void;
}

export function PaneSeparator({ label, width, min = 25, max = 75, onChange, onReset }: Props) {
  const drag = useRef<{ start: number; width: number; scale: number; latest: number } | null>(null);
  function resize(value: number, persist = true) {
    const next = Math.max(min, Math.min(max, value));
    if (drag.current) drag.current.latest = next;
    onChange(next, persist);
  }
  return <div role="separator" tabIndex={0} aria-orientation="vertical" aria-label={label}
    aria-valuenow={width} aria-valuemin={min} aria-valuemax={max} aria-valuetext={width + '%'}
    title={label} onDoubleClick={onReset}
    onPointerDown={event => {
      if (event.button !== 0 || !event.isPrimary) return;
      event.preventDefault(); // Keep the editor selection and focus during a drag.
      event.currentTarget.setPointerCapture(event.pointerId);
      drag.current = { start: event.clientX, width, latest: width, scale: 100 / event.currentTarget.parentElement!.clientWidth };
    }}
    onPointerMove={event => {
      if (!drag.current || !event.currentTarget.hasPointerCapture(event.pointerId)) return;
      const { start, width, scale } = drag.current;
      resize(width + Math.round((event.clientX - start) * scale), false);
    }}
    onLostPointerCapture={() => {
      if (drag.current && drag.current.width !== drag.current.latest) resize(drag.current.latest);
      drag.current = null;
    }}
    onKeyDown={event => {
      if (event.nativeEvent.isComposing || event.altKey || event.ctrlKey || event.metaKey) return;
      switch (event.key) {
        case 'Home': resize(min); break;
        case 'End': resize(max); break;
        case 'ArrowLeft': resize(width - 2); break;
        case 'ArrowRight': resize(width + 2); break;
        default: return;
      }
      event.preventDefault();
    }} />;
}
