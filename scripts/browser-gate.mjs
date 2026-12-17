#!/usr/bin/env node
// Synthetic HTTPS acceptance test. No user profile, installed CA, remote
// debugging port, external subscriber or application credentials are used.
import assert from 'node:assert/strict'
import { spawn, execFileSync } from 'node:child_process'
import { createHash, randomBytes, X509Certificate } from 'node:crypto'
import { once } from 'node:events'
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync } from 'node:fs'
import http from 'node:http'
import https from 'node:https'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('../', import.meta.url))
const loopback = '127.0.0.1'
const fixture = 'ss://YWVzLTEyOC1nY206ZXhhbXBsZQ@node.example.test:443#fixture'
const usage = 'usage: node scripts/browser-gate.mjs [--self-test | --help]'

function origins(port) {
  assert(Number.isInteger(port) && port > 1023 && port <= 65535, 'expected a private test port')
  const origin = label => 'https://' + label + '.example.test:' + port
  return { app: origin('app'), api: origin('api'), short: origin('short') }
}

function shortPath(href, origin) {
  const url = new URL(href)
  assert(url.origin === origin && !url.search && !url.hash && !url.username && !url.password &&
    /^\/[\w-]{4,32}$/.test(url.pathname), 'unexpected short URL')
  return url.pathname
}

async function listen(server) {
  server.listen(0, loopback)
  await once(server, 'listening')
  return server.address().port
}

// Preserve Host and Origin. The only possible upstream is our child process.
function reverseProxy(port, cert, key) {
  return https.createServer({ cert, key }, (req, res) => {
    const upstream = http.request({
      host: loopback, port, path: req.url, headers: req.headers, method: req.method,
      timeout: 5000,
    }, reply => {
      res.writeHead(reply.statusCode, reply.headers)
      reply.pipe(res)
    })
    upstream.on('timeout', () => upstream.destroy())
    upstream.on('error', () => res.writeHead(502).end())
    req.pipe(upstream)
  })
}

function request(port, ca, path, headers = {}, method = 'GET') {
  return new Promise((resolve, reject) => {
    const req = https.request({
      hostname: loopback, servername: 'app.example.test', port, ca, method, path,
      headers: { host: 'app.example.test:' + port, ...headers }, timeout: 5000,
    }, res => {
      res.resume()
      res.on('end', () => resolve({ status: res.statusCode, headers: res.headers }))
    })
    req.on('error', reject)
    req.on('timeout', () => req.destroy(new Error('loopback HTTPS timeout')))
    req.end(method === 'POST' ? '{}' : undefined)
  })
}

// A private OS pipe connects only to this new headless child. Commands and
// replies are NUL-delimited JSON. Never discover or attach to other browsers.
function protocol(child, onEvent) {
  let next = 0
  let buffer = ''
  const waiting = new Map()
  const fail = () => {
    for (const item of waiting.values()) item.reject(new Error('Chrome pipe closed'))
    waiting.clear()
  }
  child.stdio[3].on('error', fail)
  child.stdio[4].on('end', fail).on('error', fail).setEncoding('utf8').on('data', data => {
    buffer += data
    let end
    while ((end = buffer.indexOf('\0')) >= 0) {
      const message = JSON.parse(buffer.slice(0, end))
      buffer = buffer.slice(end + 1)
      const item = waiting.get(message.id)
      if (!item) {
        onEvent(message)
        continue
      }
      waiting.delete(message.id)
      if (message.error) item.reject(new Error('Chrome command failed: ' + item.method))
      else item.resolve(message.result)
    }
  })
  return (method, params = {}, sessionId) => new Promise((resolve, reject) => {
    const id = ++next
    waiting.set(id, { method, resolve, reject })
    child.stdio[3].write(JSON.stringify({ id, method, params, sessionId }) + '\0')
    setTimeout(() => {
      if (waiting.delete(id)) reject(new Error('timeout: ' + method))
    }, 15000).unref()
  })
}

async function waitFor(test, label) {
  for (let i = 0; i < 80; i++) {
    if (await test()) return
    await delay(125)
  }
  throw new Error('timeout: ' + label)
}

async function browserChecks(child, { app, api, short }) {
  const documents = new Set()
  let created = false
  const send = protocol(child, message => {
    if (message.method !== 'Network.responseReceived') return
    const { type, response } = message.params
    if (type === 'Document' && response.status === 200) documents.add(response.url)
    if (response.url === app + '/short-api/links' && [200, 201].includes(response.status)) created = true
  })
  console.log((await send('Browser.getVersion')).product)
  const { targetId } = await send('Target.createTarget', { url: 'about:blank' })
  const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true })
  const call = (method, params) => send(method, params, sessionId)
  for (const method of ['Network.enable', 'Runtime.enable', 'Page.enable']) await call(method)
  const evaluate = async expression => {
    const r = await call('Runtime.evaluate', { expression, returnByValue: true, awaitPromise: true })
    assert(!r.exceptionDetails, 'browser fixture failed to evaluate')
    return r.result.value
  }
  const navigate = async url => {
    const result = await call('Page.navigate', { url })
    assert(!result.errorText, 'local navigation failed')
    await waitFor(() => documents.has(url), 'HTTP document')
    await waitFor(() => evaluate('location.href === ' + JSON.stringify(url) +
      ' && document.readyState === "complete" && !!document.querySelector("#src")'), 'Vue application')
  }

  await navigate(app + '/')
  assert(await evaluate('isSecureContext'))
  assert.equal(await evaluate('window.__SUBWEB_CONFIG__.apiUrl'), api)
  assert.equal(await evaluate('document.querySelector("link[rel=canonical]").href'), app + '/')
  assert.equal(await evaluate("document.querySelector('meta[property=\"og:url\"]').content"), app + '/')
  console.log('Vue, HTTPS, non-443 origin, canonical and og:url passed')

  await evaluate(`(() => {
    window.testViolations = []
    addEventListener('securitypolicyviolation', e => testViolations.push(e.effectiveDirective))
    const script = document.createElement('script')
    script.text = 'window.disallowedInline = true'
    document.body.append(script)
    fetch('https://foreign.example.test:' + location.port + '/healthz').catch(() => {})
  })()`)
  await waitFor(() => evaluate('!window.disallowedInline && testViolations.some(x => x.startsWith("script-src")) && testViolations.includes("connect-src")'), 'CSP')
  console.log('Chrome enforced script-src and connect-src')

  await evaluate(`(() => {
    const input = document.querySelector('#src')
    input.value = ${JSON.stringify(fixture)}
    input.dispatchEvent(new Event('input', { bubbles: true }))
  })()`)
  const click = label => evaluate(`Array.from(document.querySelectorAll('button')).find(b => b.innerText.includes(${JSON.stringify(label)})).click()`)
  await click('生成订阅链接')
  await waitFor(() => evaluate("!!document.querySelector('.result-code')"), 'conversion URL')
  await click('生成短链')
  await waitFor(() => evaluate("!!document.querySelector('.short-row code')"), 'short link')
  const path = shortPath(await evaluate("document.querySelector('.short-row code').innerText"), short)
  assert(created, 'expected successful same-origin POST')

  await navigate(app.replace('.test:', '.test.:') + '/')
  const url = api + '/sub?target=clash&url=' + encodeURIComponent(fixture)
  const inspected = await evaluate(`fetch(${JSON.stringify(url + '&inspect=1')}).then(async r => [r.status, (await r.json()).outputNodes])`)
  assert.deepEqual(inspected, [200, 1])
  const post = await evaluate(`fetch('/short-api/links', {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ url: ${JSON.stringify(url)} })
  }).then(r => r.status)`)
  assert([200, 201].includes(post), 'dotted Origin POST failed')
  console.log('Single-dot Host, dotted CORS Inspect and same-origin short-link POST passed')
  return path
}

async function stop(child) {
  if (!child?.pid || child.exitCode !== null || child.signalCode !== null) return
  const exited = once(child, 'exit')
  child.kill('SIGTERM')
  const deadline = setTimeout(() => child.kill('SIGKILL'), 4000)
  try {
    await exited
  } finally {
    clearTimeout(deadline)
  }
}

async function run() {
  const chrome = process.env.CHROME_PATH || (process.platform === 'darwin'
    ? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome' : '/usr/bin/chromium')
  assert(existsSync(chrome), 'set CHROME_PATH to a local Chrome/Chromium executable')
  assert(existsSync(join(root, 'internal/webui/dist/frontend.1.zip')), 'build the frontend first')
  process.umask(0o077)
  const work = mkdtempSync(join(tmpdir(), 'subweb-browser-'))
  const reservation = http.createServer()
  const sink = http.createServer((_, res) => res.writeHead(403).end())
  sink.on('connect', (_, socket) => socket.destroy())
  let service, proxy, browser
  const interrupt = () => {
    process.exitCode = 1
    browser?.kill()
    service?.kill()
  }
  process.once('SIGINT', interrupt)
  process.once('SIGTERM', interrupt)
  try {
    for (const sub of ['home', 'tmp', 'data', 'profile']) mkdirSync(join(work, sub))
    const env = { PATH: '/usr/bin:/bin', HOME: join(work, 'home'), TMPDIR: join(work, 'tmp') }
    const bin = join(work, 'subweb')
    execFileSync('go', ['build', '-trimpath', '-o', bin, './cmd/subweb'], {
      cwd: root, env: { ...process.env, CGO_ENABLED: '0', GOPROXY: 'off' }, timeout: 180000,
    })
    execFileSync('openssl', ['req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '1',
      '-subj', '/CN=app.example.test', '-addext', 'subjectAltName=DNS:*.example.test',
      '-keyout', 'key.pem', '-out', 'cert.pem'], { cwd: work, env, stdio: 'ignore', timeout: 15000 })
    const cert = readFileSync(join(work, 'cert.pem'))
    const spki = new X509Certificate(cert).publicKey.export({ format: 'der', type: 'spki' })
    const pin = createHash('sha256').update(spki).digest('base64')
    const port = await listen(reservation)
    const sinkPort = await listen(sink)
    proxy = reverseProxy(port, cert, readFileSync(join(work, 'key.pem')))
    const tls = await listen(proxy)
    const urls = origins(tls)
    const sandbox = '(version 1)(allow default)(deny network*)' +
      '(allow network-outbound (remote ip "localhost:*"))(allow network-inbound (local ip "localhost:*"))'
    const launch = process.platform === 'darwin' ? ['/usr/bin/sandbox-exec', '-p', sandbox, bin] : [bin]
    await new Promise(resolve => reservation.close(resolve))
    service = spawn(launch[0], [...launch.slice(1), 'serve'], {
      cwd: work, stdio: 'ignore', env: {
        ...env, LISTEN_ADDR: loopback + ':' + port, DATA_DIR: join(work, 'data'),
        APP_DOMAIN: 'app.example.test', API_DOMAIN: 'api.example.test', SHORT_DOMAIN: 'short.example.test',
        APP_ORIGIN: urls.app, API_URL: urls.api, SHORT_ORIGIN: urls.short, SHORT_LINKS_ENABLED: 'true',
        TURNSTILE_ENABLED: 'false', MANAGED_SUBSCRIPTIONS_ENABLED: 'false',
        IP_HASH_SECRET: randomBytes(32).toString('hex'),
      },
    })
    await once(service, 'spawn')
    await waitFor(async () => {
      assert(service.exitCode === null && !service.signalCode, 'local service exited')
      return (await request(tls, cert, '/readyz')).status === 200
    }, 'local service')
    browser = spawn(chrome, [
      '--headless=new', '--no-first-run', '--no-default-browser-check', '--disable-background-networking',
      '--password-store=basic', '--use-mock-keychain', '--disable-component-update', '--disable-sync',
      '--disable-extensions', '--disable-quic', '--disable-features=MediaRouter,OptimizationHints,AutofillServerCommunication',
      '--proxy-server=http://127.0.0.1:' + sinkPort, '--proxy-bypass-list=*.example.test;*.example.test.;127.0.0.1',
      '--host-resolver-rules=MAP *.example.test 127.0.0.1, MAP *.example.test. 127.0.0.1, MAP * ~NOTFOUND, EXCLUDE 127.0.0.1',
      '--ignore-certificate-errors-spki-list=' + pin, '--remote-debugging-pipe',
      '--user-data-dir=' + join(work, 'profile'), 'about:blank',
    ], { cwd: work, env, stdio: ['ignore', 'ignore', 'ignore', 'pipe', 'pipe'] })
    await once(browser, 'spawn')
    const path = await browserChecks(browser, urls)
    const redirect = await request(tls, cert, path, { host: new URL(urls.short).host })
    assert.equal(redirect.status, 302)
    assert(redirect.headers.location?.startsWith(urls.api + '/sub?'), 'wrong short link redirect')
    const csp = (await request(tls, cert, '/')).headers['content-security-policy']
    assert(csp.includes("connect-src 'self' " + urls.api + ';') && !csp.includes('challenges.cloudflare.com'))
    assert.equal((await request(tls, cert, '/healthz', { host: 'app.example.test..' })).status, 421)
    for (const origin of [urls.app.replace('app.', 'foreign.'), 'https://app.example.test']) {
      const headers = { origin, 'content-type': 'application/json' }
      assert.equal((await request(tls, cert, '/short-api/links', headers, 'POST')).status, 403)
    }
    console.log('Short URL redirected to non-default API (302), double-dot Host (421), foreign / wrong port Origin (403)')
  } finally {
    try {
      await Promise.all([stop(browser), stop(service)])
    } finally {
      for (const server of [reservation, sink, proxy]) {
        if (server?.listening) {
          server.close()
          server.closeAllConnections()
        }
      }
      process.off('SIGINT', interrupt)
      process.off('SIGTERM', interrupt)
      rmSync(work, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 })
    }
  }
  assert(!process.exitCode && !existsSync(work), 'interrupted or cleanup incomplete')
  console.log('Browser gate PASS, temporary profile, certificates and synthetic database removed')
}

const args = process.argv.slice(2)
if (args.length === 0) {
  await run()
} else if (args.length === 1 && args[0] === '--self-test') {
  const { short } = origins(8443)
  assert.equal(shortPath(short + '/code42', short), '/code42')
  for (const port of [0, 443, 8443.5, 65536]) assert.throws(() => origins(port))
  for (const href of [short + '/a/b', short + '/code42?q', short.replace(':8443', '') + '/code42',
    short.replace('short.', 'app.') + '/code42', short.replace('://', '://user@') + '/code42']) {
    assert.throws(() => shortPath(href, short))
  }
  console.log('Browser gate self-test passed')
} else {
  console.log(usage)
  if (args.length !== 1 || args[0] !== '--help') process.exitCode = 2
}
