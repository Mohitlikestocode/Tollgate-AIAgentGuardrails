import { defineConfig } from 'vitest/config';
import react from '@vitejs/plugin-react';
import { viteSingleFile } from 'vite-plugin-singlefile';

export default defineConfig({
  plugins: [react(), ...(process.env.VITE_ROUTER === 'hash' ? [viteSingleFile()] : [])],
  server: { port: 5173, proxy: { '/v1': { target: 'http://localhost:8080', changeOrigin: true } } },
  test: { environment: 'node' }
});
