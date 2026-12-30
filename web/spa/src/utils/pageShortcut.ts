// Page commands must not intercept IME composition, editor bindings or active overlays.
export function matchesPageShortcut(event: KeyboardEvent, key: string) {
  if (event.defaultPrevented || event.isComposing || event.keyCode === 229 ||
    event.altKey || event.shiftKey || event.ctrlKey === event.metaKey || event.key.toLowerCase() !== key) return false;
  if (event.target instanceof Element && event.target.closest(
    'input, textarea, select, [contenteditable], [role="textbox"], [role="combobox"], .cm-editor, .monaco-editor',
  )) return false;
  return !document.querySelector('[role="dialog"], [role="alertdialog"], [role="menu"], dialog[open]');
}
