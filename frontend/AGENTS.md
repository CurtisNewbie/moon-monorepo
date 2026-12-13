# AGENTS.md

The Angular app lives in `frontend/moon/`; entry point `frontend/moon/src/main.ts`.

## Setup & Run

```bash
cd frontend/moon/
npm ci
ng serve  # or NODE_OPTIONS=--openssl-legacy-provider ng serve if openssl version incompatible
```

Dev server proxies all requests to `http://127.0.0.1:7070` (gatekeeper).

## Key Facts

- **Angular 11** with `NgModule`
- **Angular Material** with pink-bluegrey theme
- **TSLint** (not ESLint) — run with `ng lint`
- **Tests**: Karma/Jasmine on ChromeHeadless — `npm test -- --watch=false --browsers=ChromeHeadless`. Run them through `npm test`: the script sets `NODE_OPTIONS=--openssl-legacy-provider`, while calling `npx ng test` directly skips it and fails on current Node. One spec: `npm test -- --watch=false --include=src/app/<component>/<component>.spec.ts` (same flag on `ng test` when the script's options are already set). Specs are written by hand: the component schematic sets `skipTests: true`, so `ng generate` creates none (that setting affects generators only, never `ng build` or `ng test`).
- **File preview**: which viewer a name opens in, which endpoint serves the bytes, and why a Zip entry has no video preview — see `frontend/moon/doc/agents/preview.md` before touching a viewer, the row-click dispatch, or a preview key.
- **HTTP interceptors**: token attach and global 401/403 handling — see `frontend/moon/doc/agents/http.md`
- **Table column width**: set `.mat-column-<matColumnDef>` with `width` + `max-width` in the component stylesheet. `src/styles.css` caps every `td`/`th` at `max-width: 200px`, so a wider column without its own `max-width` silently stays 200px — see `frontend/moon/doc/agents/responsive.md`.
- `patch-package` runs on `postinstall` — patches exist in `patches/`

## i18n

**Preferred**: `trl` pure pipe in templates.

```html
{{'module' | trl:'key'}}
{{'module' | trl:'key':'paramName':paramValue}}
```

**NEVER inject TrlPipe** — pipes are templates-only.

For dynamic keys (TypeScript code), inject `I18n` service:
```typescript
constructor(private i18n: I18n) {}
this.snackBar.open(this.i18n.trl("module", "key"), "ok");
```

See `frontend/moon/doc/agents/i18n.md` for full guidelines.

## Pagination

Paged lists are driven by `ControlledPaginatorComponent`. See `frontend/moon/doc/agents/pagination.md` before wiring a list fetch or configuring a page limit — the limit has to be applied before the paginator's first fetch, which its `pageChanged` output triggers.

## Responsive layout

Layout changes at one boundary: compact at 768px and below, wide at 769px and above. `Env.isMobile()` and `Env.mobile$` (`src/common/env-util.ts`) are the only width source. See `frontend/moon/doc/agents/responsive.md` before adapting a screen — it holds the decision table, the table-column pattern, the dialog helper and the banned patterns that `npm run lint:breakpoints` enforces.

## Code review

Frontend code answers to its review contract: Angular 11 / NgModule, TSLint, i18n, pagination and the project docs above.
