// @vitest-environment happy-dom
import { createApp, nextTick } from 'vue';
import { afterEach, expect, it, onTestFinished, vi } from 'vitest';
import App from '../src/App.vue';
import { buildConversionUrl } from '../src/lib/url';

const api = 'https://api.example.com';
const source = "https://source.example/sub?name=O'Neil%25中文!*()~";
const sizes = [1023, 1024, 1025];

afterEach(() => vi.unstubAllGlobals());

function paddedSource(target: string, bytes: number) {
  const query = `target=${target}&url=${encodeURIComponent(source)}`;
  return source + 'a'.repeat(bytes - new URL(`${api}/sub?${query}`).search.slice(1).length);
}

it.each(sizes)('checks the serialized %i-byte conversion query', (size) => {
  const target = 'surge&ver=6';
  const rawUrls = paddedSource(target, size);
  const built = buildConversionUrl({
    apiUrl: api, defaultApiUrl: api, conversionMaxRequestBytes: 1024, target, rawUrls,
  });
  expect(built.ok).toBe(size <= 1024);
  if (!built.ok) return;
  const url = new URL(built.url);
  expect(url.search.slice(1)).toHaveLength(size);
  expect(url.search).toContain('target=surge&ver=6&url=');
  expect(url.search).toContain('O%27Neil%2525%E4%B8%AD%E6%96%87!*()~');
  expect(url.searchParams.get('url')).toBe(rawUrls);
});

it.each(sizes)('includes the inspection flag in the %i-byte request limit check', async (size) => {
  vi.stubGlobal('__SUBWEB_CONFIG__', { apiUrl: api, conversionMaxRequestBytes: 1024 });
  const fetch = vi.fn().mockResolvedValue(Response.json({}, { status: 400 }));
  vi.stubGlobal('fetch', fetch);
  const host = document.body.appendChild(document.createElement('div'));
  const app = createApp(App);
  app.mount(host);
  onTestFinished(() => {
    app.unmount();
    host.remove();
  });
  const src = host.querySelector<HTMLTextAreaElement>('#src')!;
  src.value = paddedSource('clash', size - '&inspect=1'.length);
  src.dispatchEvent(new Event('input'));
  host.querySelector<HTMLButtonElement>('.btn.primary')!.click();
  await nextTick();
  const inspect = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('X 光诊断'));
  expect(inspect?.disabled).toBe(false);
  inspect!.click();
  await nextTick();
  if (size > 1024) {
    expect(fetch).not.toHaveBeenCalled();
    expect(host.querySelector('[role="alert"]')?.textContent).toContain('诊断参数超过');
    return;
  }
  expect(fetch).toHaveBeenCalledOnce();
  const url = new URL(fetch.mock.calls[0][0], api);
  expect(url.search.slice(1)).toHaveLength(size);
  expect(url.searchParams.getAll('inspect')).toEqual(['1']);
  expect(url.searchParams.get('url')).toBe(src.value);
});
