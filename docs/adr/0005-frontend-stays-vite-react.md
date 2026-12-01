# 0005. The frontend stays Vite and React

- Status: accepted
- Date: 2026-12-02

## Context

SPEC.md Part C describes Next.js and Astro for the site. The finished frontend in `web/` is Vite, React and TypeScript, with a mock API and a live API mode. The rule for this project is to ship `web/` as it is.

## Decision

Keep Vite and React. Ignore the Next.js and Astro mentions in the spec. `VITE_API_MODE=mock` must always work. `VITE_API_MODE=live` calls the real API through `web/src/api/live.ts`.

## Trade-offs

- No redesign and no rewrite, so work goes into the backend.
- A static Vite build can be served by `policy-api` in Lite mode, as the spec asks.
- The docs site is a React page for now, not a separate static site generator.

## What would change this decision

Needing server-side rendering for search traffic after launch.
