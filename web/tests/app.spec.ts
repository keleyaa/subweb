import { createSSRApp } from 'vue';
import { renderToString } from '@vue/server-renderer';
import { afterEach, describe, expect, it, vi } from 'vitest';
import App from '../src/App.vue';

afterEach(() => vi.unstubAllGlobals());

describe('Subweb Studio', () => {
  it('gives advanced filtering and backend controls accessible names', async () => {
    vi.stubGlobal('window', {});
    const html = await renderToString(createSSRApp(App));
    expect(html).toContain('aria-label="包含节点正则表达式"');
    expect(html).toContain('aria-label="排除节点正则表达式"');
    expect(html).toContain('aria-label="自定义转换后端地址"');
  });

  it('explains how to configure a backend when runtime configuration is missing', async () => {
    vi.stubGlobal('window', {});
    const html = await renderToString(createSSRApp(App));
    expect(html).toContain('后端尚未配置');
    expect(html).toContain('自定义后端地址');
  });
});

describe('runtime configuration', () => {
  it('keeps the app usable when configuration contains invalid types', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
    vi.stubGlobal('window', { __SUBWEB_CONFIG__: {
      apiUrl: 42, customBackendEnabled: 'false', menuItem: 'bad',
      remoteConfigOptions: [null], conversionMaxRequestBytes: -1,
    } });
    const html = await renderToString(createSSRApp(App));
    expect(html).toContain('后端尚未配置');
    expect(html).toContain('aria-label="自定义转换后端地址"');
    expect(warn).toHaveBeenCalled();
    warn.mockRestore();
  });
});

it('renders all HTTPS menu entries in order and skips non-HTTPS links', async () => {
  vi.stubGlobal('window', { __SUBWEB_CONFIG__: { menuItem: [
    { title: 'First', link: 'https://one.example/' },
    { title: 'Insecure', link: 'http://plain.example/' },
    { title: 'Second', link: 'https://two.example/' },
    { title: 'Unsafe', link: 'javascript:void(0)' },
    { title: 'Third', link: 'https://one.example/' },
  ] } });
  const html = await renderToString(createSSRApp(App));
  const footer = html.slice(html.indexOf('<footer'), html.lastIndexOf('</footer>'));
  expect([...footer.matchAll(/<a [^>]*>([^<]+)<\/a>/gu)].map(match => match[1])).toEqual(['First', 'Second', 'Third']);
  expect(footer.match(/rel="noopener noreferrer"/gu)).toHaveLength(3);
});
