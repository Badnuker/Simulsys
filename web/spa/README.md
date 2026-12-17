# Simulsys Web SPA (`@simulsys/spa`)

Offline self-contained React 19 + TypeScript + Vite + Tailwind CSS frontend embedded into `simulsys-panel` via `internal/panel/webui/`.

## Commands (run from repository root)

- Install dependencies: `pnpm install --frozen-lockfile`
- Type-check: `pnpm --filter @simulsys/spa typecheck`
- Unit & UI tests (Vitest): `pnpm --filter @simulsys/spa test`
- Production build, including workspace dependencies: `pnpm --filter @simulsys/spa... build`
- Local dev server (proxies `/api`, `/data`, `/plugin-assets` to `SIMULSYS_PANEL_URL`, default `http://127.0.0.1:2077`): `pnpm --filter @simulsys/spa dev`

Build the SPA before compiling `simulsys-panel`. Go embeds the contents of `internal/panel/webui/dist/` at compile time. Without a frontend build the server provides the API and a fallback page.
