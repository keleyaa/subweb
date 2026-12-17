// @vitest-environment happy-dom
import { createApp, nextTick } from 'vue';
import { afterEach, expect, it, onTestFinished, vi } from 'vitest';
import App from '../src/App.vue';

afterEach(() => vi.unstubAllGlobals());

it.each([
  { providerMode: true, sourceFormat: '', expected: '客户端直连拉取' },
  { providerMode: true, sourceFormat: 'mihomo', expected: '客户端直连拉取' },
  { providerMode: false, sourceFormat: '', expected: '客户端直连拉取' },
  { providerMode: false, sourceFormat: 'mihomo', expected: '源格式：Mihomo / Clash 配置' },
])('renders the diagnostic badge for provider=$providerMode and format="$sourceFormat"', async ({ providerMode, sourceFormat, expected }) => {
  const apiUrl = 'https://api.example.com';
  vi.stubGlobal('__SUBWEB_CONFIG__', { apiUrl });
  const fetch = vi.fn().mockResolvedValue(Response.json({
    traffic: { usedBytes: 12, totalBytes: 42, expireUnix: providerMode ? 1798732800 : 1798743600 },
    warnings: ['W'.repeat(512)], filteredNodes: [{ name: 'N'.repeat(384), reason: 'unsupported' }],
    providerMode, sourceFormat, inputNodes: 0, outputNodes: 0, protocolCounts: {},
    echInputNodes: 0, echOutputNodes: 0, dnsStatus: 'not_applicable',
  }));
  vi.stubGlobal('fetch', fetch);
  const host = document.body.appendChild(document.createElement('div'));
  const app = createApp(App);
  app.mount(host);
  onTestFinished(() => {
    app.unmount();
    host.remove();
  });
  const src = host.querySelector<HTMLTextAreaElement>('#src')!;
  src.value = 'vless://11111111-1111-1111-1111-111111111111@example.com:443#HK 01';
  src.dispatchEvent(new Event('input'));
  await nextTick();
  expect(host.querySelector('#source-feedback.ok')?.textContent?.trim()).toBe('1 条 vless 节点');
  src.value = 'https://source.example/sub';
  src.dispatchEvent(new Event('input'));
  if (providerMode) {
    const label = Array.from(host.querySelectorAll('label')).find(el => el.textContent?.includes('客户端直连拉取'));
    label!.querySelector('input')!.click();
  }
  await nextTick();
  host.querySelector<HTMLButtonElement>('.btn.primary')!.click();
  await nextTick();
  Array.from(host.querySelectorAll('button')).find(el => el.textContent?.includes('X 光诊断'))!.click();
  await vi.waitFor(() => {
    expect(host.querySelector('[aria-label="X 光诊断报告"] .pane-head .badge')?.textContent).toBe(expected);
  });
  expect(host.querySelector('.traffic-meta')?.textContent).toContain('到期 2027-01-01');
  const bar = host.querySelector('[role="progressbar"]');
  expect(bar?.getAttribute('aria-label')).toBe('套餐已用流量百分比');
  expect(bar?.getAttribute('aria-valuenow')).toBe('29');
  expect(host.querySelector('.diag-log')?.textContent).toContain('W'.repeat(512));
  expect(host.querySelector('.diag-log')?.textContent).toContain('N'.repeat(384));
  expect(fetch).toHaveBeenCalledOnce();
  const query = new URL(fetch.mock.calls[0][0], apiUrl).searchParams;
  expect(query.get('mode')).toBe(providerMode ? 'provider' : null);
  expect(query.get('inspect')).toBe('1');
});
