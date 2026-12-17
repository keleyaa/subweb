// @vitest-environment happy-dom
import { createApp, nextTick } from 'vue';
import { afterEach, expect, it, onTestFinished, vi } from 'vitest';
import App from '../src/App.vue';

afterEach(() => vi.unstubAllGlobals());

async function mountStudio() {
  vi.stubGlobal('__SUBWEB_CONFIG__', {
    apiUrl: 'https://api.example.test', shortLinksEnabled: true, managedLinksEnabled: true,
  });
  const host = document.body.appendChild(document.createElement('div'));
  const app = createApp(App);
  app.mount(host);
  onTestFinished(() => {
    app.unmount();
    host.remove();
  });
  const input = (selector: string, value: string) => {
    const el = host.querySelector<HTMLInputElement | HTMLTextAreaElement>(selector)!;
    el.value = value;
    el.dispatchEvent(new Event('input'));
  };
  const button = (text: string) => Array.from(host.querySelectorAll('button')).find(
    el => el.textContent?.includes(text),
  )!;
  const generate = () => host.querySelector<HTMLButtonElement>('.btn.primary')!.click();
  input('#src', 'https://first.example.test/sub');
  generate();
  await nextTick();
  expect(host.querySelector('.result-code')?.textContent).toContain('api.example.test');
  return { host, input, button, generate };
}

function pendingRequest() {
  let finish!: (res: Response) => void;
  const pending = new Promise<Response>(resolve => { finish = resolve; });
  const request = vi.fn((_url: string, _opts: RequestInit) => pending);
  vi.stubGlobal('fetch', request);
  return { finish, request };
}

it.each(['source', 'clear', 'target', 'include', 'backend', 'switch'])('invalidates the masked result after a change to %s', async field => {
  const { host, input, button, generate } = await mountStudio();
  button('托管订阅管理').click();
  await nextTick();
  expect(button('创建托管链接').disabled).toBe(false);
  switch (field) {
    case 'source': input('#src', 'https://second.example.test/sub'); break;
    case 'clear': button('清空').click(); break;
    case 'target': host.querySelector<HTMLButtonElement>('.client-tile:not(.on)')!.click(); break;
    case 'include': input('#opt-include', 'fixture'); break;
    case 'backend': input('#opt-api', 'https://another.example.test'); break;
    case 'switch': host.querySelector<HTMLInputElement>('input[type="checkbox"]')!.click(); break;
  }
  await nextTick();
  expect(host.querySelector('.result-code')?.textContent ?? '').toBe('');
  expect(host.querySelector('.result-sheet a[href]')).toBeNull();
  expect(host.querySelector('.result-sheet .accent-btn')).toBeNull();
  expect(button('创建托管链接').disabled).toBe(true);
  expect(host.querySelector('.action-footer')?.textContent).toContain('重新生成');
  if (field === 'clear') input('#src', 'https://second.example.test/sub');
  generate();
  await nextTick();
  expect(button('创建托管链接').disabled).toBe(false);
  expect(host.querySelector('.result-code')?.textContent).toContain(field === 'backend' ? 'another.example.test' : 'api.example.test');
});

it('cancels an inspection and ignores its late report even after regeneration', async () => {
  const { host, button, input, generate } = await mountStudio();
  const { finish, request } = pendingRequest();
  button('X 光诊断').click();
  input('#src', 'https://second.example.test/sub');
  await nextTick();
  expect(request.mock.calls[0][1].signal?.aborted).toBe(true);
  generate();
  finish(Response.json({ inputNodes: 100, outputNodes: 100, dnsStatus: 'default' }));
  await new Promise(resolve => setTimeout(resolve, 0));
  await nextTick();
  expect(host.querySelector('[aria-label="X 光诊断报告"]')).toBeNull();
});

it('keeps a late short link separate from the new input and clears it on regeneration', async () => {
  const { host, button, input, generate } = await mountStudio();
  const { finish } = pendingRequest();
  button('生成短链').click();
  input('#src', 'https://second.example.test/sub');
  await nextTick();
  finish(Response.json({ shortUrl: 'https://short.example.test/prior' }));
  await vi.waitFor(() => expect(host.querySelector('.btn.primary:disabled')).toBeNull());
  expect(host.querySelector('.short-row')).toBeNull();
  expect(host.querySelector('.action-footer')?.textContent).toContain('修改前');
  generate();
  await nextTick();
  expect(host.textContent).not.toContain('short.example.test');
  expect(host.querySelector('.result-code')?.textContent).toContain('api.example.test');
});

it('keeps the management state of a submitted creation after an edit', async () => {
  const { host, input, button } = await mountStudio();
  const { finish, request } = pendingRequest();
  button('托管订阅管理').click();
  await nextTick();
  input('#hosted-admin-token', 'fixture');
  button('创建托管链接').click();
  input('#src', '');
  await nextTick();
  finish(Response.json({ url: 'https://api.example.test/managed/fixture', ownerToken: 'fixture-owner', expiresAt: 1900000000 }));
  await vi.waitFor(() => expect(host.querySelector('.hosted-state')?.textContent).toContain('/managed/fixture'));
  expect(request).toHaveBeenCalledOnce();
  expect(button('创建托管链接').disabled).toBe(true);
  expect(button('查询状态').disabled).toBe(false);
});

it.each([
  [Date.parse('2026-12-14T00:05:00+08:00') / 1000, '2026-12-14'],
  [Date.parse('2026-12-14T23:55:00+08:00') / 1000, '2026-12-14'],
  [Date.parse('2026-12-14T23:55:00Z') / 1000, '2026-12-15'],
  [Date.parse('2026-12-31T11:00:00-08:00') / 1000, '2027-01-01'],
  [1e15, '未知'],
  [-1, '未知'],
] as const)('uses the Asia/Shanghai calendar day for expiry %s', async (expireUnix, expected) => {
  const { host, button } = await mountStudio();
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(Response.json({
    traffic: { usedBytes: 16, totalBytes: 32, expireUnix }, inputNodes: 1, outputNodes: 1, dnsStatus: 'default',
  })));
  button('X 光诊断').click();
  await vi.waitFor(() => expect(host.querySelector('.traffic-meta .muted')?.textContent).toBeDefined());
  expect(host.querySelector('.traffic-meta .muted')?.textContent).toContain(expected);
});

it('does not display old links when a source is cleared and replaced during a write', async () => {
  const { host, button, input, generate } = await mountStudio();
  const { finish } = pendingRequest();
  button('生成短链').click();
  input('#src', '');
  input('#src', 'https://second.example.test/sub');
  await nextTick();
  finish(Response.json({ shortUrl: 'https://short.example.test/prior' }));
  await vi.waitFor(() => expect(host.querySelector('.btn.primary:disabled')).toBeNull());
  expect(host.textContent).not.toContain('short.example.test');
  expect(host.querySelector('.short-row')).toBeNull();
  generate();
  await nextTick();
  expect(host.querySelector('.result-code')).not.toBeNull();
});
