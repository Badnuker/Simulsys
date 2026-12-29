# Simulsys Web SPA (`@simulsys/spa`)

Offline self-contained React 19 + TypeScript + Vite + Tailwind CSS frontend embedded into `simulsys-panel` via `internal/panel/webui/`.

## Commands (run from repository root)

- Install dependencies: `pnpm install --frozen-lockfile`
- Type-check: `pnpm --filter @simulsys/spa typecheck`
- Unit & UI tests (Vitest): `pnpm --filter @simulsys/spa test`
- Production build, including workspace dependencies: `pnpm --filter @simulsys/spa... build`
- Local dev server (proxies `/api`, `/data`, `/plugin-assets` to `SIMULSYS_PANEL_URL`, default `http://127.0.0.1:2077`): `pnpm --filter @simulsys/spa dev`

Build the SPA before compiling `simulsys-panel`. Go embeds the contents of `internal/panel/webui/dist/` at compile time. Without a frontend build the server provides the API and a fallback page.

## Account and workspace interactions

Use the host components in `src/components/ui/`. They use the existing theme and locale providers; Radix Dialog and Dropdown Menu are bundled locally with their MIT notice.

- For a list with one safe destination per row, use `ResourceRow` from `src/components/common/ResourceRow.tsx`. Mark the title's native `Link` with `data-row-link` (or a button for an in-place detail panel). Passive cells delegate to it; links, form controls and text selections remain independent. Mark other custom controls with `data-row-action`. Never delegate a mutation or add a second “Open” button.
- `Menu.tsx`: pass a button as `<Menu trigger={button}>`. Use `<MenuItem onSelect={open} disabled={busy}>` for an action or `<MenuItem asChild><Link ... /></MenuItem>` for navigation. `MenuSeparator` groups actions.
- `Dialog.tsx`: control `Dialog` or right-side `Sheet` with `open`, `title`, `onClose`, `dirty` and `busy`. Use `<DialogClose type="button" className="btn">` for cancel so it follows the same guard as Escape and backdrop clicks. Close directly on successful save. For destructive actions use `ConfirmDialog` with `description`, `confirmLabel`, `onConfirm`, `busy` and `error`. Supply `returnFocus` (a stable element ref) if the opener will disappear, e.g. a menu item.
- For a full page, call `useUnsavedChanges(dirty, onDiscard, busy)` instead of adding another router blocker. The app provider guards navigation and browser history; reload uses the native warning. Clear dirty state before redirecting after save.
- `Feedback.tsx`: mount `<Toast key={successId} message={message} />` on success. Keep request errors visible in `<PersistentError message={error} onRetry={retry} />`; omit retry for field errors and associate their `id` with the input.
