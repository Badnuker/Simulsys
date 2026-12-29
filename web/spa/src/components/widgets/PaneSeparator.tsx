interface Props {
  label: string;
  width: number;
  onChange: (width: number) => void;
}

export function PaneSeparator({ label, width, onChange }: Props) {
  function resize(value: number) {
    onChange(Math.max(25, Math.min(75, value)));
  }
  return <div role="separator" tabIndex={0} aria-orientation="vertical" aria-label={label}
    aria-valuenow={width} aria-valuemin={25} aria-valuemax={75}
    onPointerDown={event => event.currentTarget.setPointerCapture(event.pointerId)}
    onPointerMove={event => {
      if (!event.currentTarget.hasPointerCapture(event.pointerId)) return;
      const { left, width } = event.currentTarget.parentElement!.getBoundingClientRect();
      resize(Math.round((event.clientX - left) * 100 / width));
    }}
    onKeyDown={event => {
      if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return;
      event.preventDefault();
      resize(width + (event.key === 'ArrowLeft' ? -2 : 2));
    }} />;
}
