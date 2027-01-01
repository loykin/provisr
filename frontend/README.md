# provisr web UI

The UI that `provisr serve` shows under `/ui`: React, TypeScript and Vite, with
the tables, forms and theme of `@loykin/designkit` and `@loykin/gridkit`. It
talks to the server only through the HTTP API described in the
[main README](../README.md#http-api).

## Development

Use Node.js 24, the version CI uses.

```shell
npm ci
npm run dev        # http://localhost:5173/ui/
```

The dev server forwards `/api` to a running provisr at `http://localhost:8080`.
Set `PROVISR_BACKEND_URL` to use another one.

| Command | Purpose |
|---------|---------|
| `npm run dev` | Dev server with hot reload |
| `npm run lint` | Lint with oxlint |
| `npm run build` | Type check and build into `dist/` |
| `npm run test:e2e` | Playwright tests against a real server |

The end-to-end tests build and start provisr themselves, so they need Go. Install
their browser once with `npx playwright install chromium`.

## Updating the embedded UI

The binary embeds `internal/ui/dist`, which is committed so that `go install`
works without Node.js. After a change in this directory run, in the root of the
repository:

```shell
make ui
```

and commit `internal/ui/dist` with the change. CI builds the UI again and fails if
the result differs.

## Theme

- `src/lib/theme.ts` holds the primary color and the choice of light or dark mode.
  The choice is kept in the browser; without one the UI follows the system.
- `src/index.css` holds the surface colors of the dark mode.
- `index.html` sets the mode before the first paint, and `public/favicon.svg` is
  the icon.
