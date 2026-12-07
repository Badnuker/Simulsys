# Simulsys Web SPA (`@simulsys/spa`)

Offline self-contained React 19 + TypeScript + Vite + Tailwind CSS frontend embedded into `simulsys-panel` via `internal/panel/webui/`.

## Commands (run from repository root)

- Install dependencies: `pnpm install`
- Type-check: `pnpm --filter @simulsys/spa typecheck`
- Unit & UI tests (Vitest): `pnpm --filter @simulsys/spa test`
- Production build (emits into `internal/panel/webui/dist/` for `go:embed`): `pnpm --filter @simulsys/spa build`
- Local dev server (proxies `/api`, `/data`, `/plugin-assets` to `SIMULSYS_PANEL_URL`, default `http://127.0.0.1:2077`): `pnpm --filter @simulsys/spa dev`

`internal/panel/webui/dist/placeholder.txt` remains tracked while built dist files are gitignored, so `go test ./...` always succeeds even without running Node/Vite.
