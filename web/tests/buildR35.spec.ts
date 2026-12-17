/// <reference types="node" />
import { execFileSync } from 'node:child_process'
import { cpSync, existsSync, lstatSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, symlinkSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { unzipSync } from 'fflate'
import { expect, it } from 'vitest'

const root = fileURLToPath(new URL('../../', import.meta.url))

it('prunes obsolete hashed assets only after a successful isolated build', () => {
  const dir = mkdtempSync(join(tmpdir(), 'subweb-vite-'))
  const dist = join(dir, 'internal/webui/dist')
  const assets = join(dist, 'assets')
  const archive = join(dist, 'frontend.1.zip')
  const build = () => execFileSync(process.execPath, [join(root, 'node_modules/vite/bin/vite.js'), 'build'], {
    cwd: dir, stdio: 'pipe', timeout: 15000,
  })
  try {
    cpSync(join(root, 'web/public'), join(dir, 'web/public'), { recursive: true })
    cpSync(join(root, 'vite.config.mjs'), join(dir, 'vite.config.mjs'))
    symlinkSync(join(root, 'node_modules'), join(dir, 'node_modules'), 'junction')
    writeFileSync(join(dir, 'web/index.html'), '<script type="module" src="/app.js"></script>')
    writeFileSync(join(dir, 'web/app.js'), 'console.log("first")')
    build()
    const old = readdirSync(assets).find(name => name.endsWith('.js'))!
    expect(old).toBeTruthy()
    writeFileSync(join(assets, 'keep.js'), 'manual')
    writeFileSync(join(assets, 'manual-settings.js'), 'unrelated')
    mkdirSync(join(assets, 'index-12345678.js'))
    if (process.platform !== 'win32') symlinkSync('keep.js', join(assets, 'index-87654321.js'))
    writeFileSync(join(dir, 'web/app.js'), 'const =')
    expect(() => build()).toThrow()
    expect(existsSync(archive)).toBe(false)
    expect(existsSync(join(assets, old))).toBe(true)
    expect(lstatSync(join(dist, 'frontend.0.zip')).size).toBe(0)
    writeFileSync(join(dir, 'web/app.js'), 'console.log("second")')
    build()
    expect(existsSync(join(assets, old))).toBe(false)
    expect(readFileSync(join(assets, 'keep.js'), 'utf8')).toBe('manual')
    expect(readFileSync(join(assets, 'manual-settings.js'), 'utf8')).toBe('unrelated')
    expect(lstatSync(join(assets, 'index-12345678.js')).isDirectory()).toBe(true)
    if (process.platform !== 'win32') expect(lstatSync(join(assets, 'index-87654321.js')).isSymbolicLink()).toBe(true)
    const files = unzipSync(readFileSync(archive))
    const scripts = Object.keys(files).filter(name => name.endsWith('.js'))
    expect(scripts).toHaveLength(1)
    expect(Buffer.from(files[scripts[0]])).toEqual(readFileSync(join(dist, scripts[0])))
    expect(Buffer.from(files['index.html']).toString()).toContain(scripts[0])
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
}, 50000)
