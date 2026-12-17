import { lstatSync, readFileSync, readdirSync, rmSync, unlinkSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { strToU8, zipSync } from "fflate";
import { fileURLToPath, URL } from 'node:url';
import { defineConfig } from 'vitest/config';
import { loadEnv } from 'vite';
import vue from '@vitejs/plugin-vue';

const fromRoot = (p) => fileURLToPath(new URL(p, import.meta.url));
const allowedPublicFiles = new Set([
  'apple-touch-icon.png', 'favicon.svg', 'icon-192.png', 'icon-512.png',
  'robots.txt', 'site.webmanifest', 'sitemap.xml',
]);
const generatedAsset = /^assets\/[A-Za-z0-9_-]+-[A-Za-z0-9_-]{8,}\.(?:m?js|css|svg|png|woff2)$/u;
// Vite's default filename hash is eight characters. Only remove siblings
// of files emitted in this build, never arbitrary similarly named files.
const assetFamily = name => name.replace(/-[A-Za-z0-9_-]{8}(?=\.[^.]+$)/u, '');
const zipTimestamp = new Date(2000, 0, 1);

function bundleEmbeddedFrontend() {
  const dist = fromRoot('./internal/webui/dist');
  const archive = join(dist, 'frontend.1.zip');
  return {
    name: 'bundle-embedded-frontend',
    apply: 'build',
    buildStart() {
      // A failed transform must never leave the previous build available to Go.
      rmSync(archive, { force: true });
      const publicDir = fromRoot('./web/public');
      const publicFiles = readdirSync(publicDir, { withFileTypes: true });
      for (const entry of publicFiles) {
        if (entry.isFile() && (entry.name.startsWith('.') || entry.name === 'Thumbs.db')) continue;
        if (!entry.isFile() || !allowedPublicFiles.has(entry.name)) {
          this.error(`Unexpected web/public entry: ${entry.name}. Update the build and HTTP allowlists for a new public file.`);
        }
      }
      for (const name of allowedPublicFiles) {
        if (!publicFiles.some((entry) => entry.name === name && entry.isFile())) {
          this.error(`Required web/public/${name} is missing or is not a regular file`);
        }
      }
    },
    closeBundle(error) {
      if (error) rmSync(archive, { force: true });
    },
    writeBundle(options, output) {
      // Restrict cleanup to regular files in our own output directory.
      // Keep the last assets intact if a transform failed before writing.
      if (!options.dir || resolve(options.dir) !== dist) return;
      const assets = join(dist, 'assets');
      if (!lstatSync(dist).isDirectory() || !lstatSync(assets, { throwIfNoEntry: false })?.isDirectory()) return;
      const emitted = new Set(Object.keys(output).filter(name => generatedAsset.test(name)).map(assetFamily));
      for (const entry of readdirSync(assets, { withFileTypes: true })) {
        const name = `assets/${entry.name}`;
        if (entry.isFile() && generatedAsset.test(name) && emitted.has(assetFamily(name)) && !Object.hasOwn(output, name)) {
          unlinkSync(join(assets, entry.name));
        }
      }
    },
    generateBundle: {
      order: 'post',
      handler(_options, output) {
        const files = {};
        for (const [name, entry] of Object.entries(output)) {
          if (name !== 'index.html' && !generatedAsset.test(name)) {
            this.error(`Unexpected frontend build output: ${name}`);
          }
          const data = entry.type === 'chunk' ? entry.code : entry.source;
          files[name] = typeof data === 'string' ? strToU8(data) : data;
        }
        if (!Object.hasOwn(files, 'index.html')) this.error('Frontend build did not emit index.html');
        for (const name of allowedPublicFiles) {
          const source = readFileSync(fromRoot(`./web/public/${name}`));
          files[name] = source;
          this.emitFile({ type: 'asset', fileName: name, source });
        }
        this.emitFile({ type: 'asset', fileName: 'frontend.0.zip', source: '' });
        this.emitFile({
          type: 'asset', fileName: 'frontend.1.zip',
          source: zipSync(files, { level: 0, mtime: zipTimestamp }),
        });
      },
    },
  };
}

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, fromRoot('.'), ['SUBWEB_PORT', 'APP_DOMAIN', 'API_DOMAIN']);
  const localPort = env.SUBWEB_PORT?.trim() || '18080';
  const appDomain = (env.APP_DOMAIN?.trim() || 'app.local.test').toLowerCase();
  const apiDomain = (env.API_DOMAIN?.trim() || 'api.local.test').toLowerCase();
  return {
    root: fromRoot('./web'),
    base: '/',
    plugins: [vue(), bundleEmbeddedFrontend()],
    resolve: {
      alias: {
        '@': fromRoot('./web/src'),
      },
    },
    server: {
      proxy: {
        '^/sub(?:\\?|$)': {
          target: `http://127.0.0.1:${localPort}`,
          headers: { host: apiDomain },
        },
        '/managed/': {
          target: `http://127.0.0.1:${localPort}`,
          headers: { host: apiDomain },
        },
        '/short-api': {
          target: `http://127.0.0.1:${localPort}`,
          headers: { host: appDomain, origin: `https://${appDomain}` },
        },
        '/managed-api': {
          target: `http://127.0.0.1:${localPort}`,
          headers: { host: appDomain, origin: `https://${appDomain}` },
        },
        '/conf': {
          target: `http://127.0.0.1:${localPort}`,
          headers: { host: appDomain },
        },
      },
    },
    build: {
      outDir: fromRoot('./internal/webui/dist'),
      // This directory includes a tracked Go embed placeholder. Never
      // clear it before a possibly failing frontend build.
      emptyOutDir: false,
      copyPublicDir: false,
      target: 'es2020',
      sourcemap: false,
    },
    test: {
      environment: 'node',
      include: ['tests/**/*.spec.ts'],
    },
  };
});
