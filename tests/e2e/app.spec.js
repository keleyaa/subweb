const { readFile } = require('node:fs/promises');
const { expect, test } = require('@playwright/test');
const { applyBrowserPreferences } = require('./helpers/browserPreferences');

const EDITOR_ORIGIN = 'http://127.0.0.1:4173';

test.beforeEach(async ({ page }) => {
  await page.route('**/sub?*', async (route) => {
    await route.fulfill({ status: 200, contentType: 'text/plain', body: 'proxy-providers:\n  demo:\n' });
  });
});

function recordBrowserErrors(page) {
  const errors = [];

  page.on('console', (message) => {
    if (message.type() === 'error' || message.type() === 'warning') {
      errors.push(`${message.type()}: ${message.text()}`);
    }
  });
  page.on('pageerror', (error) => errors.push(`pageerror: ${error.message}`));

  return errors;
}

async function fillSubscriptionUrls(page, value) {
  await page.getByLabel('订阅链接').fill(value);
}

async function selectTarget(page, name) {
  const group = page.getByRole('radiogroup', { name: '客户端格式' });
  const pill = group.locator('label.opt').filter({ has: page.getByRole('radio', { name, exact: true }) });
  if ((await pill.count()) === 0) {
    await page.locator('[data-edit="target-extra"]').click();
  }
  await pill.click();
}

test('an empty custom rule selection cannot reuse a default conversion', async ({ page }) => {
  await page.goto('/');
  await fillSubscriptionUrls(page, 'https://source.example.test/sub');
  await page.getByRole('button', { name: '转换并复制' }).click();
  await page.locator('[data-edit="config"]').click();
  await page.getByRole('radio', { name: '自定义远程配置地址' }).check();
  await page.getByRole('button', { name: '完成' }).click();
  await expect(page.locator('[data-edit="config"]')).toContainText('自定义地址待填写');
  await expect(page.getByRole('button', { name: '复制订阅', exact: true })).toHaveCount(0);
  let shortRequests = 0;
  await page.route('**/short-api/links', (route) => { shortRequests++; return route.abort(); });
  await page.getByRole('button', { name: '生成并复制短链' }).click();
  await expect(page.getByText('请先输入远程配置地址，或选择后端默认配置。')).toBeVisible();
  expect(shortRequests).toBe(0);
  await page.getByRole('button', { name: '转换并复制' }).click();
  await expect(page.getByText('请先输入远程配置地址，或选择后端默认配置。')).toBeVisible();
});

test('serves the favicon as a static SVG resource', async ({ page }) => {
  const favicon = await page.request.get('/favicon.svg');
  expect(favicon.status()).toBe(200);
  expect(favicon.headers()['content-type']).toContain('image/svg+xml');
  expect(await favicon.text()).toContain('<svg');

  const faviconHead = await page.request.head('/favicon.svg');
  expect(faviconHead.status()).toBe(200);
  expect(faviconHead.headers()['content-type']).toContain('image/svg+xml');
  expect(await faviconHead.body()).toHaveLength(0);
});

test('converts, copies, and creates a short link through the same-origin adapter', async ({ context, page }) => {
  const browserErrors = recordBrowserErrors(page);
  let shortRequestContentType = '';
  await context.grantPermissions(['clipboard-read', 'clipboard-write'], { origin: EDITOR_ORIGIN });
  await page.route('**/conf/config.js', async (route) => {
    await route.fulfill({
      contentType: 'application/javascript',
      body: `window.config = ${JSON.stringify({
        apiUrl: 'https://api.ml1.one',
        menuItem: [],
        remoteConfigOptions: [],
      })};`,
    });
  });
  await page.route('**/short-api/links', async (route) => {
    shortRequestContentType = route.request().headers()['content-type'] ?? '';
    await route.fulfill({
      contentType: 'application/json',
      status: 201,
      body: JSON.stringify({
        code: 'e2e-result',
        shortUrl: 'https://short.example.test/e2e-result',
        expiresAt: '2099-01-01T00:00:00.000Z',
      }),
    });
  });

  await page.goto('/');
  await expect(page).toHaveTitle('Subconverter Web');
  await expect(page.getByRole('link', { name: 'Subconverter，返回首页' })).toBeVisible();
  await expect(page.locator('.link')).toHaveText('补全订阅后显示链接');

  await fillSubscriptionUrls(page, 'https://subscription.example.test/feed?token=preview-sentinel');
  await expect(page.locator('.link')).toContainText('https://api.ml1.one/sub?target=clash');
  await page.getByRole('button', { name: '转换并复制' }).click();

  const expectedUrl =
    'https://api.ml1.one/sub?target=clash&url=https%3A%2F%2Fsubscription.example.test%2Ffeed%3Ftoken%3Dpreview-sentinel';
  await expect(page.locator('.link')).not.toContainText('preview-sentinel');
  await expect(page.locator('.link')).not.toHaveAttribute('title', /preview-sentinel/);
  await expect(page.getByLabel('转换链接')).not.toHaveValue(/preview-sentinel/);
  await expect(page.getByRole('button', { name: '复制订阅' })).toBeVisible();
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(expectedUrl);
  await expect(page.locator('.status')).toHaveText('订阅链接已复制');

  await page.getByRole('button', { name: '生成并复制短链' }).click();
  await expect(page.getByLabel('短链')).toHaveValue('https://short.example.test/e2e-result');
  await expect(page.getByRole('button', { name: '复制短链' })).toBeVisible();
  await page.getByLabel('在预览中显示完整 token').check();
  await expect(page.locator('.link')).toHaveText(expectedUrl);
  expect(shortRequestContentType).toMatch(/^application\/json(?:;|$)/i);
  expect(browserErrors).toEqual([]);
});

test('downloads a confirmed Stash direct config without requests or persisted data', async ({ page }) => {
  const signed = 'https://source.example.test/nodes?z=a%2Fb&token=synthetic%2Csecret&z=3';
  const requests = [];
  page.on('request', (request) => {
    if (request.url().includes('source.example.test') || /\/(?:sub|short-api|managed-api)(?:[/?]|$)/u.test(request.url())) requests.push(request.resourceType());
  });
  await page.goto('/');
  await fillSubscriptionUrls(page, ` ${signed} `);
  await selectTarget(page, 'Stash');
  const directPanel = page.getByText('生成客户端直拉配置', { exact: true });
  await expect(directPanel).toBeVisible();
  await directPanel.click();
  await expect(page.getByText('原链接能在客户端直接导入时，无需转换，也无需生成此文件。')).toBeVisible();
  await expect(page.getByRole('button', { name: /复制原/u })).toHaveCount(0);
  const downloadButton = page.getByRole('button', { name: '下载客户端直拉配置' });
  const confirmStash = page.getByRole('checkbox', { name: /我确认原链接返回Stash/u });
  await expect(downloadButton).toBeDisabled();
  await confirmStash.check();
  const downloadEvent = page.waitForEvent('download');
  await downloadButton.click();
  const download = await downloadEvent;
  expect(download.suggestedFilename()).toBe('subweb-stash.yaml');
  const content = await readFile(await download.path(), 'utf8');
  expect(content).toContain(`url: "${signed}"`);
  expect(content).toContain('use: [Subweb-Source]');
  expect(await page.evaluate(() => JSON.stringify([Object.entries(localStorage), Object.entries(sessionStorage)]))).not.toContain('synthetic%2Csecret');
  await fillSubscriptionUrls(page, signed.replace('secret', 'next'));
  await expect(downloadButton).toBeDisabled();
  await confirmStash.check();
  await selectTarget(page, 'Loon');
  await expect(downloadButton).toBeDisabled();
  await selectTarget(page, 'Shadowrocket');
  await expect(directPanel).toHaveCount(0);
  await expect(page.getByRole('button', { name: '转换并复制' })).toBeVisible();
  expect(requests).toEqual([]);
});

test('copies first and checks the actual conversion URL only when asked', async ({ page }) => {
  let requests = 0;
  await page.route('**/conf/config.js', (route) => route.fulfill({
    contentType: 'application/javascript',
    body: 'window.config = { apiUrl: "https://api.example.test/" };',
  }));
  await page.route('**/sub?*', async (route) => {
    requests += 1;
    const params = new URL(route.request().url()).searchParams;
    expect(params.get('target')).toBe('surge');
    expect(params.get('ver')).toBe('6');
    await route.fulfill({
      status: requests === 1 ? 400 : 200,
      contentType: ['application/problem+json', 'text/html', 'text/plain'][requests - 1],
      body: ['{}', '<p>Sign in</p>', '#!MANAGED-CONFIG example'][requests - 1],
      headers: { 'access-control-allow-origin': EDITOR_ORIGIN },
    });
  });
  await page.goto('/');
  await fillSubscriptionUrls(page, 'https://subscription.example.test/token');
  await selectTarget(page, 'Surge 6');
  await page.getByRole('button', { name: '转换并复制' }).click();
  await expect(page.getByText(/Surge 6：.*远程配置/)).toBeVisible();
  await expect(page.getByText(/专用 DNS、ECH 或规则可能丢失/)).toBeVisible();
  expect(requests).toBe(0);
  await page.getByRole('button', { name: '检查订阅' }).click();
  await expect(page.getByText('订阅检查失败（HTTP 400）。请核对订阅链接和所选客户端格式后重试。')).toBeVisible();
  await page.getByRole('button', { name: '检查订阅' }).click();
  await expect(page.getByText('后端未返回预期的配置。')).toBeVisible();
  await page.getByRole('button', { name: '检查订阅' }).click();
  await expect(page.getByText('后端已返回配置；请在客户端导入验证。')).toBeVisible();
  expect(requests).toBe(3);
  await selectTarget(page, 'Mihomo');
  await expect(page.getByText('后端已返回配置；请在客户端导入验证。')).toHaveCount(0);
  await page.locator('[data-edit="api"]').click();
  await page.getByRole('radio', { name: '自定义后端 API 地址' }).check();
  await page.locator('#manual-api-url').fill('https://converter.example.test');
  await page.getByRole('button', { name: '完成' }).click();
  await page.getByRole('button', { name: '转换并复制' }).click();
  await expect(page.getByText('自定义后端不在这里检查，请在客户端导入验证。')).toBeVisible();
  await expect(page.getByRole('button', { name: '检查订阅' })).toHaveCount(0);
  expect(requests).toBe(3);
});

test('previews and exports local Mihomo or sing-box without uploading the source', async ({ page }) => {
  const source = await readFile(`${__dirname}/../fixtures/mihomo-local-preserve.yaml`, 'utf8');
  const requests = [];
  page.on('request', (request) => {
    const url = new URL(request.url());
    if (url.protocol === 'blob:') return;
    if (url.origin !== EDITOR_ORIGIN || request.method() !== 'GET' || /\/(?:sub|short-api|managed-api)(?:[/?]|$)/u.test(url.pathname) || url.search.includes('fixture')) requests.push(url.pathname);
  });
  await page.goto('/');
  await page.getByText('处理本地 Mihomo 配置（保留 DNS / ECH）', { exact: true }).click();
  const picker = page.getByLabel('Mihomo YAML 文件（最大 512 KiB）');
  const preview = page.getByRole('button', { name: '预览本地处理' });
  const download = page.getByRole('button', { name: '下载本地配置' });
  const domain = page.getByLabel('本地覆写：精确直连域名');
  const load = (content) => picker.setInputFiles({ name: 'fixture.yaml', mimeType: 'text/yaml', buffer: Buffer.from(content) });
  await expect(preview).toBeDisabled();
  await load(source);
  await domain.fill('new.example.test');
  await preview.click();
  await expect(page.getByText('将新增 1 条直连规则，其余配置保持原样。')).toBeVisible();
  await page.locator('[data-edit="config"]').click();
  await page.getByRole('button', { name: '完成' }).click();
  await expect(download).toBeVisible();
  const yamlEvent = page.waitForEvent('download');
  await download.click();
  const yaml = await yamlEvent;
  expect(yaml.suggestedFilename()).toBe('subweb-mihomo-overlay.yaml');
  expect((await readFile(await yaml.path(), 'utf8')).replace('  - "DOMAIN,new.example.test,DIRECT"\n', '')).toBe(source);

  await domain.fill('changed.example.test');
  await expect(download).toHaveCount(0);
  await page.getByLabel('处理方式').selectOption('singbox');
  await preview.click();
  await expect(download).toBeVisible();
  const jsonEvent = page.waitForEvent('download');
  await download.click();
  const json = await jsonEvent;
  expect(json.suggestedFilename()).toBe('subweb-sing-box.json');
  const config = JSON.parse(await readFile(await json.path(), 'utf8'));
  expect(config.outbounds[0].tls.ech.query_server_name).toBe('ech.private.example.test');
  expect(config.dns.servers[2].server).toBe('private-dns.example.test');

  await load(source.replace('  ipv6: false', '  enhanced-mode: fake-ip'));
  await expect(download).toHaveCount(0);
  await preview.click();
  await expect(page.getByText(/无法保留这组 DNS 设置/u)).toBeVisible();
  await expect(download).toHaveCount(0);
  await expect(page.getByText('01234567-89ab-cdef-0123-456789abcdef', { exact: false })).toHaveCount(0);
  const persisted = await page.evaluate(() => JSON.stringify([Object.entries(localStorage), Object.entries(sessionStorage)]));
  expect(persisted).not.toContain('private-dns.example.test');
  expect(persisted).not.toContain('01234567-89ab-cdef-0123-456789abcdef');
  expect(requests).toEqual([]);
});

test('explains known subscription failures without exposing upstream text', async ({ page }) => {
  const diagnosticCases = [
    [504, 'upstream_timeout', {}, '后端转换超时，请稍后重试；多条订阅可拆成单条检查。'],
    [403, 'dns_timeout', {}, '后端解析订阅或远程配置域名超时，请稍后重试。'],
    [403, 'dns_unresolvable', {}, '后端无法解析订阅或远程配置的域名。请核对地址，或尝试恢复默认规则。'],
    [429, 'rate_limited', { retryAfterSeconds: 30 }, '检查过于频繁，请在 30 秒后重试。'],
    [429, 'rate_limited', { retryAfterSeconds: 'secret-upstream-token' }, '检查过于频繁，请稍后重试。'],
    [429, 'concurrency_limited', {}, '转换服务正忙，请稍后重试。'],
    [403, 'private_address', {}, '后端不允许访问私网地址，请改用公网 HTTPS 订阅或远程配置地址。'],
    [403, 'url_not_allowed', {}, '输入不符合后端访问策略，请检查是否使用公网 HTTPS 地址或受支持的节点链接。'],
    [502, 'upstream_error', {}, '后端未能生成配置，无法确定具体原因。请确认原订阅可用，再核对客户端格式和远程配置。'],
    [400, 'unknown_secret-upstream-token', {}, '订阅检查失败（HTTP 400）。请核对订阅链接和所选客户端格式后重试。'],
    [429, 'rate_limited', { detail: 'x'.repeat(8192), retryAfterSeconds: 30 }, '订阅检查失败（HTTP 429）。请核对订阅链接和所选客户端格式后重试。'],
  ];
  let index = 0;
  await page.route('**/sub?*', async (route) => {
    const [status, code, fields] = diagnosticCases[index++];
    await route.fulfill({
      status,
      contentType: 'application/problem+json; charset=utf-8',
      body: JSON.stringify({ status, code, detail: 'secret-upstream-token', ...fields }),
      headers: { 'access-control-allow-origin': EDITOR_ORIGIN },
    });
  });

  await page.goto('/');
  await fillSubscriptionUrls(page, 'https://subscription.example.test/token');
  await page.getByRole('button', { name: '转换并复制' }).click();
  for (const [, , , message] of diagnosticCases) {
    await page.getByRole('button', { name: '检查订阅' }).click();
    await expect(page.getByText(message, { exact: true })).toBeVisible();
    await expect(page.getByText(/secret-upstream-token/)).toHaveCount(0);
  }
  expect(index).toBe(diagnosticCases.length);
});

test('uses one fixed graphite dark surface without a theme control', async ({ page }) => {
  const browserErrors = recordBrowserErrors(page);
  await page.goto('/');

  await expect(page.getByRole('button', { name: /切换到.*模式/ })).toHaveCount(0);
  const background = await page.locator('body').evaluate((element) => getComputedStyle(element).backgroundColor);
  expect(background).toBe('rgb(10, 11, 14)');
  await expect(page.locator('.studio-card')).toBeVisible();
  await expect(page.locator('#subscription-urls')).toBeVisible();
  await expect(page.getByRole('heading', { name: '订阅转换' })).toBeVisible();
  expect(browserErrors).toEqual([]);
});

test('offers the latest client formats with a client-specific accent', async ({ page }) => {
  await page.goto('/');
  await fillSubscriptionUrls(page, 'https://subscription.example.test/token');
  const accent = () =>
    page.locator('form.studio-shell').evaluate((element) =>
      getComputedStyle(element).getPropertyValue('--client-accent').trim(),
    );

  await expect(page.locator('.opt', { hasText: 'Mihomo' })).toBeVisible();
  await expect(page.locator('.opt', { hasText: 'Surge 6' })).toBeVisible();
  await expect(page.locator('.opt', { hasText: 'Stash' })).toBeVisible();
  await expect(page.locator('.opt', { hasText: 'Sing-box' })).toBeVisible();
  expect(await accent()).toBe('#d4f25a');

  await page.locator('.opt', { hasText: 'Surge 6' }).click();
  await expect(page.locator('.link')).toContainText('target=surge&ver=6');
  expect(await accent()).toBe('#ff8a5c');

  await page.locator('.opt', { hasText: 'Stash' }).click();
  await expect(page.locator('.link')).toContainText('target=stash');
  expect(await accent()).toBe('#7cc7ff');

  const extraToggle = page.locator('[data-edit="target-extra"]');
  await expect(extraToggle).toHaveText('更多格式 (8)');
  await expect(page.locator('.opt', { hasText: 'Shadowrocket' })).toHaveCount(0);

  await extraToggle.click();
  await expect(extraToggle).toHaveText('收起更多格式');
  await expect(extraToggle).toHaveAttribute('aria-expanded', 'true');
  const extraPill = page.locator('.opt', { hasText: 'Shadowrocket' });
  await expect(extraPill).toBeVisible();

  await extraPill.click();
  await expect(page.locator('.link')).toContainText('target=shadowrocket');
  expect(await accent()).toBe('#8fa8ff');

  await extraToggle.click();
  await expect(extraToggle).toHaveText('更多格式 (8)');
  await expect(extraToggle).toHaveAttribute('aria-expanded', 'false');
  await expect(page.locator('.opts-extra')).toHaveCount(0);
  await expect(extraPill).toBeVisible();

  await extraToggle.click();
  await expect(extraToggle).toHaveText('收起更多格式');
  await expect(page.locator('.opts-extra')).toBeVisible();
});

test('loads Turnstile only after challenge_required and retries the same conversion automatically', async ({
  page,
}) => {
  let attempts = 0;
  await page.route('https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit', async (route) => {
    await route.fulfill({
      contentType: 'application/javascript',
      body: "window.turnstile={render:(_host,options)=>{setTimeout(()=>options.callback('e2e-token'),0);return 1},remove:()=>{}};",
    });
  });
  await page.route('**/short-api/links', async (route) => {
    attempts += 1;
    const request = route.request().postDataJSON();
    if (attempts === 1) {
      await route.fulfill({
        status: 403,
        contentType: 'application/problem+json',
        body: JSON.stringify({
          type: 'https://myurls.invalid/problems/challenge-required',
          title: 'Challenge required',
          status: 403,
          code: 'challenge_required',
          requestId: 'req-e2e',
          challenge: { provider: 'turnstile', siteKey: 'site-e2e' },
        }),
      });
      return;
    }
    expect(request.challengeToken).toBe('e2e-token');
    await route.fulfill({
      status: 201,
      contentType: 'application/json',
      body: JSON.stringify({
        code: 'challenge-result',
        shortUrl: 'https://short.example.test/challenge-result',
        expiresAt: '2099-01-01T00:00:00.000Z',
      }),
    });
  });

  await page.goto('/');
  await expect(page.locator('script[data-turnstile]')).toHaveCount(0);
  await fillSubscriptionUrls(page, 'https://subscription.example.test/challenge');
  await page.getByRole('button', { name: '转换并复制' }).click();
  await page.getByRole('button', { name: '生成并复制短链' }).click();
  await expect(page.getByLabel('短链')).toHaveValue('https://short.example.test/challenge-result');
  expect(attempts).toBe(2);
});

test('retries a failed Turnstile script load without reloading the page', async ({ page }) => {
  let scriptAttempts = 0;
  let shortLinkAttempts = 0;
  await page.route('https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit', async (route) => {
    scriptAttempts += 1;
    if (scriptAttempts === 1) {
      await route.abort('failed');
      return;
    }
    await route.fulfill({
      contentType: 'application/javascript',
      body: "window.turnstile={render:(_host,options)=>{setTimeout(()=>options.callback('recovered-token'),0);return 1},remove:()=>{}};",
    });
  });
  await page.route('**/short-api/links', async (route) => {
    shortLinkAttempts += 1;
    const request = route.request().postDataJSON();
    if (shortLinkAttempts < 3) {
      await route.fulfill({
        status: 403,
        contentType: 'application/problem+json',
        body: JSON.stringify({
          type: 'https://myurls.invalid/problems/challenge-required',
          title: 'Challenge required',
          status: 403,
          code: 'challenge_required',
          requestId: `req-retry-${shortLinkAttempts}`,
          challenge: { provider: 'turnstile', siteKey: 'site-e2e' },
        }),
      });
      return;
    }
    expect(request.challengeToken).toBe('recovered-token');
    await route.fulfill({
      status: 201,
      contentType: 'application/json',
      body: JSON.stringify({
        code: 'challenge-recovered',
        shortUrl: 'https://short.example.test/challenge-recovered',
        expiresAt: '2099-01-01T00:00:00.000Z',
      }),
    });
  });

  await page.goto('/');
  await fillSubscriptionUrls(page, 'https://subscription.example.test/challenge-retry');
  await page.getByRole('button', { name: '转换并复制' }).click();
  await page.getByRole('button', { name: '生成并复制短链' }).click();
  await expect(page.getByText('验证服务暂时不可用，请稍后重试。')).toBeVisible();
  await page.getByRole('button', { name: '生成并复制短链' }).click();
  await expect(page.getByLabel('短链')).toHaveValue('https://short.example.test/challenge-recovered');
  expect(scriptAttempts).toBe(2);
  expect(shortLinkAttempts).toBe(3);
});

test('shows and enforces the short-link rate-limit retry window', async ({ page }) => {
  let attempts = 0;
  await page.route('**/short-api/links', async (route) => {
    attempts += 1;
    if (attempts === 1) {
      await route.fulfill({
        status: 429,
        contentType: 'application/problem+json',
        body: JSON.stringify({
          type: 'https://myurls.invalid/problems/rate-limited',
          title: 'Too many requests',
          status: 429,
          code: 'rate_limited',
          requestId: 'req-rate-limit',
          retryAfterSeconds: 2,
        }),
      });
      return;
    }
    await route.fulfill({
      status: 201,
      contentType: 'application/json',
      body: JSON.stringify({
        code: 'rate-recovered',
        shortUrl: 'https://short.example.test/rate-recovered',
        expiresAt: '2099-01-01T00:00:00.000Z',
      }),
    });
  });

  await page.goto('/');
  await fillSubscriptionUrls(page, 'https://subscription.example.test/rate-limit');
  await page.getByRole('button', { name: '转换并复制' }).click();
  const shortButton = page.locator('button.result-action-button');
  await shortButton.click();
  await expect(page.getByText('短链请求过于频繁，请在 2 秒后重试。')).toBeVisible();
  await expect(shortButton).toBeDisabled();
  await expect(page.getByRole('button', { name: /请等待 [12] 秒/ })).toBeDisabled();
  await expect.poll(() => attempts).toBe(1);
  await page.waitForTimeout(2_100);
  await expect(shortButton).toBeEnabled();
  await shortButton.click();
  await expect(page.getByLabel('短链')).toHaveValue('https://short.example.test/rate-recovered');
});

test('keeps the complete workflow within a 390px mobile viewport', async ({ page }) => {
  const browserErrors = recordBrowserErrors(page);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/');

  await expect(page.getByRole('link', { name: 'Subconverter，返回首页' })).toBeVisible();
  await expect(page.locator('#subscription-urls')).toBeVisible();
  await expect(page.getByRole('button', { name: '转换并复制' })).toBeVisible();
  const widths = await page.evaluate(() => ({
    document: document.documentElement.scrollWidth,
    viewport: window.innerWidth,
  }));

  expect(widths.document).toBeLessThanOrEqual(widths.viewport);
  expect(browserErrors).toEqual([]);
});

test('keeps generated links selectable when clipboard access is rejected', async ({ page }) => {
  await page.addInitScript(() => {
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: () => Promise.reject(new Error('denied')) },
    });
    Document.prototype.execCommand = () => false;
  });
  await page.goto('/');
  await fillSubscriptionUrls(page, 'https://subscription.example.test/manual-copy');
  await page.getByRole('button', { name: '转换并复制' }).click();

  await expect(page.getByLabel('完整链接')).toHaveValue(/manual-copy/);
  await expect(page.getByText('链接已生成，请手动复制')).toBeVisible();
  await expect(page.getByText(/复制成功/)).toHaveCount(0);
});

test('invalidates copied state as soon as a conversion input changes', async ({ context, page }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write'], { origin: EDITOR_ORIGIN });
  await page.goto('/');
  await fillSubscriptionUrls(page, 'https://subscription.example.test/original');
  await page.getByRole('button', { name: '转换并复制' }).click();
  await expect(page.locator('.status')).toHaveText('订阅链接已复制');

  await selectTarget(page, 'Sing-box');
  await expect(page.locator('.status')).toHaveText('');
  await expect(page.getByRole('button', { name: '复制订阅' })).toHaveCount(0);
  await expect(page.locator('.link')).toContainText('target=singbox');
});

test('opens one editor at a time and restores focus to the triggering token', async ({ page }) => {
  await page.goto('/');
  const configToken = page.locator('[data-edit="config"]');
  await configToken.focus();
  await page.keyboard.press('Enter');
  await expect(page.locator('#editor')).toBeVisible();
  await expect(configToken).toHaveAttribute('aria-expanded', 'true');

  const moreToken = page.locator('[data-edit="more"]');
  await moreToken.click();
  await expect(page.locator('#editor')).toBeVisible();
  await expect(moreToken).toHaveAttribute('aria-expanded', 'true');
  await expect(configToken).toHaveAttribute('aria-expanded', 'false');

  await page.keyboard.press('Escape');
  await expect(page.locator('#editor')).toHaveCount(0);
  await expect(moreToken).toBeFocused();
});

test('applies and resets advanced parameter drafts through the parameter trigger', async ({ page }) => {
  await page.goto('/');
  const moreToken = page.locator('[data-edit="more"]');
  await moreToken.click();
  await page.getByLabel('只保留包含这些词的节点').fill('Hong Kong');
  await page.getByRole('button', { name: '保存高级参数' }).click();
  await expect(moreToken).toContainText('只保留「Hong Kong」');

  await moreToken.click();
  await page.getByRole('button', { name: '重置高级参数' }).click();
  await expect(moreToken).toContainText('按默认');
});

test('honors reduced motion for the editor and primary button', async ({ page }) => {
  await page.goto('/');
  const restore = await applyBrowserPreferences(page, {
    reducedMotion: 'reduce',
  });
  await expect(page.locator('.studio-card')).toHaveCSS('backdrop-filter', 'none');
  await expect(page.locator('.primary-action-button')).toHaveCSS('transition-property', 'background-color');
  await page.locator('[data-edit="config"]').click();
  await expect(page.locator('#editor')).toHaveCSS('transform', 'none');
  await restore();
});

test('displays only the requested sanitized inspection and invalidates it on editing', async ({ page }) => {
  let asked = 0;
  await page.route('**/conf/config.js', (route) => route.fulfill({
    contentType: 'application/javascript',
    body: 'window.config = { apiUrl: "https://api.example.test" };',
  }));
  await page.route('**/sub?*', (route) => {
    asked += 1;
    expect(new URL(route.request().url()).searchParams.get('inspect')).toBe('1');
    return route.fulfill({
      json: {
        inspection: 1, outputStatus: 'parsed', output: { kind: 'provider', deferred: true },
        sources: [{ status: 'parsed', kind: 'mihomo', nodes: 2 }, { status: 'unavailable', kind: 'private-fixture' }],
        comparison: { dns: 'dropped', ech: 'private-fixture', rules: 'changed' },
      },
      headers: { 'access-control-allow-origin': EDITOR_ORIGIN },
    });
  });
  await page.goto('/');
  await fillSubscriptionUrls(page, 'https://example.test/sub\nhttps://example.test/another');
  await page.getByRole('button', { name: '转换并复制' }).click();
  expect(asked).toBe(0);
  await page.getByRole('button', { name: '检查订阅' }).click();
  await expect(page.getByText(/来源检查不完整/)).toBeVisible();
  const providerHint = page.getByText(/可能不支持第三方订阅转换，或限制云服务器 IP/u);
  await expect(providerHint).toBeVisible();
  await expect(providerHint).toContainText('体检无法确认是否有此限制');
  await expect(providerHint).toContainText('先在客户端直接更新原链接');
  await expect(page.getByText(/DNS 丢弃 · ECH 无法判断 · 规则 变更/)).toBeVisible();
  await expect(page.getByText('private-fixture', { exact: false })).toHaveCount(0);
  expect(asked).toBe(1);
  await selectTarget(page, 'Surge 6');
  await expect(page.getByText(/来源检查不完整/)).toHaveCount(0);
  await expect(providerHint).toHaveCount(0);
});

test('does not confuse source format or address policy with possible provider restrictions', async ({ page }) => {
  let index = 0;
  const cases = [
    { status: 'blocked', label: '来源 1：地址不允许' },
    { status: 'unrecognized', label: '来源 1：未识别格式' },
    { status: 'parsed', label: '源节点条目：0 个', missingNodes: 0 },
    { status: 'parsed', label: '源节点条目：1 个', missingNodes: 1 },
  ];
  await page.route('**/conf/config.js', (route) => route.fulfill({
    contentType: 'application/javascript',
    body: 'window.config = { apiUrl: "https://api.example.test" };',
  }));
  await page.route('**/sub?*', (route) => {
    const { status, missingNodes } = cases[index++];
    return route.fulfill({
      json: {
        inspection: 1,
        outputStatus: 'parsed',
        output: { kind: 'mihomo', nodes: 1 },
        sources: [status === 'parsed' ? { status, kind: 'mihomo', nodes: 1 } : { status }],
        comparison: { missingNodes },
      },
      headers: { 'access-control-allow-origin': EDITOR_ORIGIN },
    });
  });

  await page.goto('/');
  await fillSubscriptionUrls(page, 'https://subscription.example.test/token');
  await page.getByRole('button', { name: '转换并复制' }).click();
  expect(index).toBe(0);
  const providerHint = page.getByText(/可能不支持第三方订阅转换，或限制云服务器 IP/u);
  for (const { label, missingNodes } of cases) {
    await page.getByRole('button', { name: '检查订阅' }).click();
    await expect(page.getByText(label)).toBeVisible();
    if (missingNodes > 0) {
      await expect(providerHint).toBeVisible();
      await expect(page.getByText(/节点筛选、去重或目标格式不支持/u)).toBeVisible();
    } else {
      await expect(providerHint).toHaveCount(0);
    }
  }
  expect(index).toBe(cases.length);
});

test('offers original import and requires a current preview before copying an overlay', async ({ page }) => {
  let requests = 0;
  await page.route('**/conf/config.js', (route) => route.fulfill({
    contentType: 'application/javascript', body: 'window.config = { apiUrl: "https://api.example.test" };',
  }));
  await page.route('**/sub?*', (route) => {
    requests += 1;
    const params = new URL(route.request().url()).searchParams;
    const native = params.get('native') === '1';
    if (native) expect(params.get('direct')).toBe('overlay.example.test');
    return route.fulfill({ json: {
      inspection: 1, outputStatus: 'parsed', output: { kind: 'mihomo', nodes: 1 },
      sources: [{ status: 'parsed', kind: 'mihomo', nodes: 2, expiresAt: 1800000000, traffic: { used: 8, total: 10 } }],
      comparison: { dns: 'kept', ech: 'kept', rules: 'kept' },
      ...(native ? { changes: { rulesAdded: 1, duplicates: 1 } } : {}),
    }, headers: { 'access-control-allow-origin': EDITOR_ORIGIN } });
  });
  await page.goto('/');
  await fillSubscriptionUrls(page, 'https://example.test/sub');
  await page.getByRole('button', { name: '转换并复制' }).click();
  await expect(page.getByRole('button', { name: '复制原始订阅链接' })).toHaveCount(0);
  await page.getByRole('button', { name: '检查订阅' }).click();
  await expect(page.getByRole('button', { name: '复制原始订阅链接' })).toBeVisible();
  await expect(page.getByText(/来源到期：/)).not.toHaveText('来源到期：未知');
  await expect(page.getByText('来源流量：已用 8 B / 10 B。')).toBeVisible();
  await page.getByText('Mihomo 同格式覆写', { exact: true }).click();
  await page.getByLabel('精确直连域名（可留空）', { exact: true }).fill('overlay.example.test');
  await page.getByRole('checkbox', { name: /只合并名称/ }).check();
  await expect(page.getByRole('button', { name: '确认并复制覆写链接' })).toHaveCount(0);
  await page.getByRole('button', { name: '预览覆写' }).click();
  await expect(page.getByText(/新增 1 条规则，合并 1 个/)).toBeVisible();
  await expect(page.getByRole('button', { name: '确认并复制覆写链接' })).toBeVisible();
  await page.getByLabel('精确直连域名（可留空）', { exact: true }).fill('changed.example.test');
  await expect(page.getByRole('button', { name: '确认并复制覆写链接' })).toHaveCount(0);
  expect(requests).toBe(2);
});

test('allows opt-in managed publishing and keeps the management token out of persistent browser state', async ({ page }) => {
  const actions = [];
  const admin = 'a'.repeat(64);
  const owner = 'b'.repeat(64);
  await page.route('**/conf/config.js', (route) => route.fulfill({
    contentType: 'application/javascript',
    body: 'window.config = { apiUrl: "https://api.example.test", managedLinksEnabled: true, managedSnapshotsEnabled: false };',
  }));
  const createResponse = Promise.withResolvers();
  await page.route('**/managed-api/links', async (route) => {
    const payload = route.request().postDataJSON();
    actions.push(payload.action);
    if (payload.action === 'create') {
      expect(payload.adminToken).toBe(admin);
      expect(payload.keepSnapshot).toBe(false);
      await createResponse.promise;
      return route.fulfill({ status: 201, json: { url: `https://api.example.test/managed/${'c'.repeat(64)}`, ownerToken: owner, lastResult: 'never', expiresAt: 1800000000 } });
    }
    expect(payload.ownerToken).toBe(owner);
    return route.fulfill({ json: { revoked: true } });
  });
  await page.goto('/');
  await fillSubscriptionUrls(page, 'https://example.test/sub');
  await page.getByRole('button', { name: '转换并复制' }).click();
  await page.getByText('托管订阅链接', { exact: true }).click();
  await page.getByLabel('发布令牌').fill(admin);
  await page.getByRole('button', { name: '发布托管链接' }).click();
  try {
    await expect.poll(() => actions).toEqual(['create']);
    await page.locator('[data-edit="config"]').click();
  } finally {
    createResponse.resolve();
  }
  await page.getByRole('button', { name: '完成' }).click();
  await expect(page.getByRole('button', { name: '复制管理令牌' })).toBeVisible();
  await expect(page.getByText(/尚未刷新/)).toBeVisible();
  await expect(page.getByLabel('发布令牌')).toHaveValue('');
  await page.locator('[data-edit="config"]').click();
  await page.getByRole('button', { name: '完成' }).click();
  await expect(page.getByLabel('管理令牌', { exact: true })).toHaveValue(owner);
  expect(await page.evaluate(() => String(Object.values(localStorage)) + String(Object.values(sessionStorage)))).not.toContain(owner);
  page.once('dialog', (dialog) => dialog.accept());
  await page.getByRole('button', { name: '撤销托管链接' }).click();
  await expect(page.getByText('链接已撤销。')).toBeVisible();
  expect(actions).toEqual(['create', 'revoke']);
});
