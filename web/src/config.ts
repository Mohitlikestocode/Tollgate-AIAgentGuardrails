export type ApiMode = 'mock' | 'live';

export const config = {
  apiMode: (import.meta.env.VITE_API_MODE ?? 'mock') as ApiMode,
  apiUrl: (import.meta.env.VITE_API_URL ?? '') as string,
  /** The public repository. */
  githubUrl: 'https://github.com/Mohitlikestocode/Tollgate-AIAgentGuardrails',
  docsUrl: '/docs',
  /** Pages that are open at launch. Everything else renders the "Coming soon" page with the early-access toggle.
      See SITE.md. Flip a flag to true to open a page. */
  open: {
    landing: true, demo: true, docs: true, changelog: true,
    app: import.meta.env.VITE_API_MODE === 'live', // the real console: open when the build talks to the real backend
    pricing: false, blog: false, security: false
  }
} as const;
