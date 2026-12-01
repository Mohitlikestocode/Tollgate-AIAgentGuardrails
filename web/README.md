# Tollgate web

Marketing site and console for Tollgate, built with Vite, React 18, TypeScript and react-router.

```bash
npm install
npm run dev        # http://localhost:5173, runs on mock data
npm run build      # typecheck + production build
npm test           # unit tests for cohort, diff, format helpers
```

## Routes
| Path | What | Status |
|---|---|---|
| `/` | Landing page | open |
| `/docs`, `/changelog` | Docs and changelog | open |
| `/pricing`, `/blog`, `/security` | "Coming soon" page with early-access box | gated |
| `/login` | Sign-in screen (Microsoft, GitHub, email link). Goes to the demo until `open.app` is true | open |
| `/demo/*` | Full console on example data. Always works, needs no backend | open |
| `/app/*` | Real console against the API | closed until `config.open.app = true` |

Console pages (same under `/demo` and `/app`): `home`, `rollouts`, `rollouts/:id`, `policies`, `policies/:key`, `insights`, `insights/:id`, `agents`, `audit`, `settings`.

## Mock vs live API
`VITE_API_MODE=mock` (default) uses `src/api/mock.ts`. `VITE_API_MODE=live` uses `src/api/live.ts` against `VITE_API_URL` (dev proxy sends `/v1` to `localhost:8080`). Both implement the `TollgateApi` interface in `src/api/client.ts`, so no page changes when the backend arrives. See `HANDOFF.md`.

## Layout
```
src/api/          client interface, mock, live, hooks (useAsync, useRolloutStream)
src/components/   ui (Button, Pill, Card, Dialog, Tabs, toasts), tollgate (CohortField, StageTrack, GateRow...), marketing, reactbits
src/layouts/      MarketingLayout (fixed nav + footer band), ConsoleLayout (sidebar, env switcher, cmdk, theme)
src/pages/        marketing/, console/
src/styles/       tokens.css (colors, light + dark), base.css, marketing.css, app.css
src/config.ts     feature flags, GitHub URL (replace [YOUR-ORG] before launch)
```

## Licenses
`src/components/reactbits/` holds React Bits components (MIT + Commons Clause, license notices kept in each file). Keep them out of the Apache-2.0 core packages. Replace or buy a license before offering Tollgate as a paid hosted product.
