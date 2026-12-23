import { defineConfig } from 'vitest/config';
import react from '@vitejs/plugin-react';
import { viteSingleFile } from 'vite-plugin-singlefile';

/** Puts the public site address into the link preview tags. Set VITE_SITE_URL when you deploy, e.g. https://tollgate.dev */
const siteUrl = (process.env.VITE_SITE_URL ?? '').replace(/\/$/, '');
const siteTags = { name: 'tollgate-site-url', transformIndexHtml: (html: string) => html.replaceAll('__SITE_URL__', siteUrl) };

export default defineConfig({
  plugins: [react(), siteTags, ...(process.env.VITE_ROUTER === 'hash' ? [viteSingleFile()] : [])],
  server: { port: 5173, proxy: { '/v1': { target: 'http://localhost:8080', changeOrigin: true } } },
  test: { environment: 'node' }
});
