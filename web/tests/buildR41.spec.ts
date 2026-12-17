/// <reference types="node" />
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { createLogger, resolveConfig, version } from 'vite'
import { expect, it, vi } from 'vitest'

const fromRoot = (path: string) => fileURLToPath(new URL('../../' + path, import.meta.url))

it('pins the installed Vite version outside the affected GHSA-p4f5-76q4-ffq7 range', () => {
  const manifest = JSON.parse(readFileSync(fromRoot('package.json'), 'utf8'))
  const lock = JSON.parse(readFileSync(fromRoot('package-lock.json'), 'utf8'))
  expect(manifest.devDependencies.vite).toBe(version)
  expect(lock.packages[''].devDependencies.vite).toBe(version)
  expect(lock.packages['node_modules/vite'].version).toBe(version)
  expect(version).not.toMatch(/^8\.3\.[0-6]$/)
})

it('keeps the development server on loopback by default', async () => {
  const logger = createLogger()
  const warn = vi.spyOn(logger, 'warn')
  const config = await resolveConfig({
    configFile: fromRoot('vite.config.mjs'),
    customLogger: logger,
    envDir: false,
  }, 'serve')
  expect(warn.mock.calls.filter(([message]) => message.includes('envFile'))).toEqual([])
  expect(config.inlineConfig.envDir).toBe(false)
  expect([undefined, false, 'localhost', '127.0.0.1', '::1']).toContain(config.server.host)
})
