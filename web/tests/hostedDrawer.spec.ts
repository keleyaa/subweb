// @vitest-environment happy-dom
import { createApp, nextTick } from 'vue';
import { afterEach, expect, it, onTestFinished, vi } from 'vitest';
import App from '../src/App.vue';
import HostedDrawer from '../src/components/HostedDrawer.vue';

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

async function mountDrawer(inStudio = false, strict?: string) {
  if (inStudio) vi.stubGlobal('__SUBWEB_CONFIG__', { managedLinksEnabled: true, apiUrl: 'https://api.example' });
  const host = document.body.appendChild(document.createElement('div'));
  const app = inStudio ? createApp(App) : createApp(HostedDrawer, {
    conversionUrl: 'https://api.example/sub?target=clash&url=https://source.example/sub' + (strict ? `&strict=${strict}` : ''),
    snapshotsEnabled: true,
  });
  app.mount(host);
  onTestFinished(() => {
    app.unmount();
    host.remove();
  });
  host.querySelector<HTMLButtonElement>('.hosted .disclosure-trigger')!.click();
  await nextTick();
  const input = (id: string) => {
    const field = host.querySelector<HTMLInputElement>(id)!;
    field.value = 'fixture';
    field.dispatchEvent(new Event('input'));
  };
  input('#hosted-owner-token');
  input('#hosted-admin-token');
  await nextTick();
  const click = (label: string) => {
    const button = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.trim() === label);
    expect(button?.disabled).toBe(false);
    button!.click();
  };
  return { host, click };
}

it.each(['1', 'true', 'TRUE', 'TrUe'])('blocks hosted creation for strict=%s before sending a request', async strict => {
  const request = vi.fn().mockResolvedValue(new Response(null, { status: 400 }));
  vi.stubGlobal('fetch', request);
  const { host, click } = await mountDrawer(false, strict);
  click('创建托管链接');
  await nextTick();
  expect(request).not.toHaveBeenCalled();
  expect(host.textContent).toContain('托管订阅暂不支持严格 DNS 模式');
});

it.each(['0', 'false'])('allows hosted creation for strict=%s', async strict => {
  const request = vi.fn().mockResolvedValue(new Response(null, { status: 400 }));
  vi.stubGlobal('fetch', request);
  const { host, click } = await mountDrawer(false, strict);
  click('创建托管链接');
  await vi.waitFor(() => expect(host.textContent).toContain('托管转换参数无效'));
  expect(request).toHaveBeenCalledTimes(1);
});

async function mountCopyActions() {
  const { host, click } = await mountDrawer(true);
  const src = host.querySelector<HTMLTextAreaElement>('#src')!;
  src.value = 'https://source.example/sub';
  src.dispatchEvent(new Event('input'));
  host.querySelector<HTMLButtonElement>('.btn.primary')!.click();
  await nextTick();
  expect(host.querySelector('.result-code')?.textContent).toContain('api.example');
  const main = host.querySelector<HTMLButtonElement>('.result-sheet .accent-btn')!;
  const url = 'https://api.example/managed/test';
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(Response.json({ url, lastResult: 'live' })));
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal('navigator', { clipboard: { writeText } });
  vi.useFakeTimers();
  click('查询状态');
  await vi.advanceTimersByTimeAsync(1);
  const [link, owner] = host.querySelectorAll<HTMLButtonElement>('.hosted-state button');
  function delayNextWrite() {
    let succeed!: () => void;
    let fail!: () => void;
    const pending = new Promise<void>((resolve, reject) => {
      succeed = resolve;
      fail = () => reject(new Error('late failure'));
    });
    writeText.mockReturnValueOnce(pending);
    return { succeed, fail };
  }
  return { host, main, link, owner, url, writeText, delayNextWrite };
}

it.each(['result', 'hosted'])('reselects the %s fallback on every synchronous clipboard failure', async scope => {
  const { host, main, link, owner, url } = await mountCopyActions();
  vi.stubGlobal('navigator', {});
  const result = scope === 'result';
  const selector = result ? '#copy-fallback' : '#hosted-copy-fallback';
  const value = 'https://api.example/sub?target=clash&url=https%3A%2F%2Fsource.example%2Fsub';
  const attempts: [HTMLButtonElement, string][] = result
    ? [[main, value], [main, value]]
    : [[link, url], [owner, 'fixture']];
  for (const [button, expected] of attempts) {
    button.focus();
    button.click();
    await nextTick();
    const fields = host.querySelectorAll<HTMLTextAreaElement>(selector);
    expect(fields).toHaveLength(1);
    const field = fields[0];
    expect(field.value).toBe(expected);
    expect(document.activeElement === field).toBe(true);
    expect([field.selectionStart, field.selectionEnd]).toEqual([0, expected.length]);
    field.setSelectionRange(0, 0);
  }
});

it('shows copy feedback only on the selected hosted action in the studio', async () => {
  const { host, main, link, owner, url, writeText, delayNextWrite } = await mountCopyActions();
  for (const [button, other, value] of [[link, owner, url], [owner, link, 'fixture']] as const) {
    button.click();
    await vi.advanceTimersByTimeAsync(1);
    expect(writeText).toHaveBeenLastCalledWith(value);
    expect(main.classList.contains('copied')).toBe(false);
    expect(other.classList.contains('copied')).toBe(false);
    expect(button.classList.contains('copied')).toBe(true);
    expect(button.textContent).toContain('已复制');
  }
  await vi.advanceTimersByTimeAsync(1600);
  expect(owner.classList.contains('copied')).toBe(false);

  // A slow first write cannot relabel the newer copy or show a stale fallback.
  const pending = delayNextWrite();
  owner.click();
  link.click();
  await vi.advanceTimersByTimeAsync(1);
  pending.fail();
  await vi.advanceTimersByTimeAsync(1);
  expect(link.classList.contains('copied')).toBe(true);
  expect(host.querySelector('.copy-fallback')).toBeNull();

  main.click();
  await vi.advanceTimersByTimeAsync(1);
  expect(main.classList.contains('copied')).toBe(true);
  writeText.mockRejectedValueOnce(new Error('clipboard unavailable'));
  link.click();
  await vi.advanceTimersByTimeAsync(1);
  expect(link.classList.contains('copied')).toBe(false);
  expect(main.classList.contains('copied')).toBe(true);
  expect(host.querySelector<HTMLTextAreaElement>('.hosted .copy-fallback textarea')?.value).toBe(url);
  await vi.advanceTimersByTimeAsync(1600);
  expect(main.classList.contains('copied')).toBe(false);
});

it.each(['result', 'hosted'])('keeps a delayed %s copy failure after the other panel succeeds', async (scope) => {
  const { host, main, link, writeText, delayNextWrite } = await mountCopyActions();
  const [first, second] = scope === 'result' ? [main, link] : [link, main];
  const pending = delayNextWrite();
  first.click();
  second.click();
  await vi.advanceTimersByTimeAsync(1);
  expect(second.classList.contains('copied')).toBe(true);
  pending.fail();
  await vi.advanceTimersByTimeAsync(1);
  const panel = host.querySelector(scope === 'result' ? '.action-footer' : '.hosted')!;
  expect(panel.querySelector('[role="alert"]')?.textContent).toContain('复制失败');
  expect(panel.querySelector<HTMLTextAreaElement>('.copy-fallback textarea')?.value).toBe(writeText.mock.calls[0][0]);
  expect(first.classList.contains('copied')).toBe(false);
  expect(second.classList.contains('copied')).toBe(true);
  await vi.advanceTimersByTimeAsync(1600);
  expect(second.classList.contains('copied')).toBe(false);
  expect(panel.querySelector('.copy-fallback')).not.toBeNull();
});

it('keeps both manual copy fields independent when overlapping writes fail', async () => {
  const { host, main, owner, writeText } = await mountCopyActions();
  writeText.mockRejectedValue(new Error('clipboard unavailable'));
  main.click();
  owner.click();
  await vi.advanceTimersByTimeAsync(1);
  const result = host.querySelector<HTMLTextAreaElement>('#copy-fallback');
  expect(result?.value).toBe(writeText.mock.calls[0][0]);
  expect(host.querySelector<HTMLTextAreaElement>('#hosted-copy-fallback')?.value).toBe('fixture');
  host.querySelector<HTMLButtonElement>('.hosted .copy-fallback button')!.click();
  await nextTick();
  expect(host.querySelector('#hosted-copy-fallback')).toBeNull();
  expect(host.querySelector('#copy-fallback')).toBe(result);
});

it('keeps the pending drawer copy when a new result is generated', async () => {
  const { host, owner, delayNextWrite } = await mountCopyActions();
  const pending = delayNextWrite();
  owner.click();
  host.querySelector<HTMLButtonElement>('.btn.primary')!.click();
  pending.succeed();
  await vi.advanceTimersByTimeAsync(1);
  expect(owner.classList.contains('copied')).toBe(true);
});

it('ignores a pending drawer failure after closing without losing the result copy', async () => {
  const { host, owner, main, delayNextWrite } = await mountCopyActions();
  const result = delayNextWrite();
  main.click();
  const hosted = delayNextWrite();
  owner.click();
  const toggle = host.querySelector<HTMLButtonElement>('.hosted .disclosure-trigger')!;
  toggle.click();
  await vi.advanceTimersByTimeAsync(100);
  toggle.click();
  await vi.advanceTimersByTimeAsync(100);
  hosted.fail();
  result.succeed();
  await vi.advanceTimersByTimeAsync(1);
  expect(host.querySelector('.copy-fallback')).toBeNull();
  expect(main.classList.contains('copied')).toBe(true);
});

it('keeps manual copying of managed links and owner tokens inside the drawer', async () => {
  const { host, link, owner, url, writeText } = await mountCopyActions();
  const drawer = host.querySelector('.hosted')!;
  writeText.mockRejectedValue(new Error('clipboard unavailable'));
  for (const [button, value] of [[link, url], [owner, 'fixture']] as const) {
    button.click();
    await vi.advanceTimersByTimeAsync(1);
    expect(host.querySelector('.action-footer .alert.error')).toBeNull();
    expect(host.querySelector('#copy-fallback')).toBeNull();
    expect(drawer.querySelector('[role="alert"]')?.textContent).toContain('复制失败');
    const field = drawer.querySelector<HTMLTextAreaElement>('.copy-fallback textarea')!;
    expect(field.value).toBe(value);
    expect(field.readOnly).toBe(true);
    expect(document.activeElement).toBe(field);
    expect(field.selectionStart).toBe(0);
    expect(field.selectionEnd).toBe(value.length);
    drawer.querySelector<HTMLButtonElement>('.copy-fallback button')!.click();
    await nextTick();
    expect(drawer.querySelector('.copy-fallback')).toBeNull();
    expect(drawer.querySelector('[role="alert"]')).toBeNull();
  }
});

it('clears the hosted fallback when the drawer closes or the owner changes', async () => {
  const { host, owner, writeText } = await mountCopyActions();
  writeText.mockRejectedValue(new Error('clipboard unavailable'));
  owner.click();
  await vi.advanceTimersByTimeAsync(1);
  expect(host.querySelector('#hosted-copy-fallback')).not.toBeNull();
  const toggle = host.querySelector<HTMLButtonElement>('.hosted .disclosure-trigger')!;
  toggle.click();
  await vi.advanceTimersByTimeAsync(100);
  toggle.click();
  await vi.advanceTimersByTimeAsync(100);
  expect(host.querySelector('.copy-fallback')).toBeNull();
  host.querySelectorAll<HTMLButtonElement>('.hosted-state .actions button')[1].click();
  await vi.advanceTimersByTimeAsync(1);
  expect(host.querySelector('#hosted-copy-fallback')).not.toBeNull();
  const token = host.querySelector<HTMLInputElement>('#hosted-owner-token')!;
  token.value = 'changed';
  token.dispatchEvent(new Event('input'));
  await nextTick();
  expect(host.querySelector('.copy-fallback')).toBeNull();
});

it.each([true, false])('explains oversized snapshots with availability %s', async (available) => {
  const { host, click } = await mountDrawer();
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(Response.json({
    url: 'https://api.example/managed/test', lastResult: 'live', keepSnapshot: true,
    snapshotAvailable: available, snapshotTooLarge: true,
  })));
  click('查询状态');
  await vi.waitFor(() => expect(host.textContent).toContain('超过 512 KiB，未更新快照'));
  expect(host.textContent).toContain(available ? '可回退至上次快照' : '暂无可用快照');
});

it.each([
  ['创建托管链接', 90_000],
  ['查询状态', 30_000],
  ['轮换链接', 30_000],
  ['撤销托管', 30_000],
] as const)('uses the expected deadline for %s', async (label, timeout) => {
  const { click } = await mountDrawer();
  vi.useFakeTimers();
  const pending = vi.fn((_url: string, { signal }: { signal: AbortSignal }) =>
    new Promise<Response>((_, reject) => {
      signal.addEventListener('abort', () => reject(signal.reason), { once: true });
    }));
  vi.stubGlobal('fetch', pending);
  click(label);
  const { signal } = pending.mock.calls[0][1];
  await vi.advanceTimersByTimeAsync(timeout - 1);
  expect(signal.aborted).toBe(false);
  await vi.advanceTimersByTimeAsync(1);
  expect(signal.aborted).toBe(true);
});

it('shows local expiry, warns at 14 days and updates after renewal', async () => {
  const { host, click } = await mountDrawer();
  vi.useFakeTimers();
  vi.setSystemTime(new Date(2026, 11, 13, 12));
  const result = (days: number) => Response.json({
    url: 'https://api.example/managed/test', lastResult: 'live',
    expiresAt: Date.now() / 1000 + days * 86_400,
  });
  vi.stubGlobal('fetch', vi.fn().mockResolvedValueOnce(result(15)).mockImplementationOnce(async () => result(90)));
  click('查询状态');
  await vi.advanceTimersByTimeAsync(1);
  const panel = host.querySelector('.hosted-state')!;
  expect(panel.textContent).toContain('2026年12月28日');
  expect(panel.textContent).toContain('剩余 15 天');
  expect(panel.textContent).not.toContain('轮换可续期');
  await vi.advanceTimersByTimeAsync(86_400_000);
  expect(panel.textContent).toContain('剩余 14 天');
  expect(panel.textContent).toContain('轮换可续期 90 天');
  click('轮换链接');
  await vi.advanceTimersByTimeAsync(1);
  expect(panel.textContent).toContain('剩余 90 天');
  expect(panel.textContent).not.toContain('轮换可续期');
});

it.each([
  ['never', '尚未刷新', ''],
  ['live', '刷新成功', 'ok'],
  ['error', '刷新失败', 'warn'],
  ['unrecognized', '状态未知', ''],
])('uses the same localized %s status in both badges', async (lastResult, label, tone) => {
  const { host, click } = await mountDrawer();
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(Response.json({ url: 'https://api.example/managed/test', lastResult })));
  click('查询状态');
  await vi.waitFor(() => expect(host.querySelectorAll('.badge')).toHaveLength(2));
  for (const badge of host.querySelectorAll('.badge')) {
    expect(badge.textContent).toContain(label);
    expect(badge.classList.contains('ok')).toBe(tone === 'ok');
    expect(badge.classList.contains('warn')).toBe(tone === 'warn');
  }
});

it.each([['创建托管链接', 429], ['查询状态', 503]] as const)('shows Retry-After for %s (%i)', async (action, status) => {
  const request = vi.fn().mockResolvedValue(new Response(null, { status, headers: { 'Retry-After': '61' } }));
  vi.stubGlobal('fetch', request);
  const { host, click } = await mountDrawer();
  click(action);
  await vi.waitFor(() => expect(host.textContent).toContain('2 分钟'));
  expect(request).toHaveBeenCalledOnce();
});

it.each([
  [400, 'config_invalid', '分流配置'], [400, 'invalid_regex', '正则表达式'],
  [400, 'invalid_query', '转换参数'], [400, 'strict_not_supported_for_managed', '严格'],
  [403, 'url_not_allowed', '公网'], [404, 'not_found', '未找到'],
  [403, 'origin_not_allowed', '访问域名'], [401, 'unauthorized', '管理令牌'],
  [409, 'quota_exceeded', '256'], [502, 'upstream_timeout', '超时'],
  [503, 'store_unavailable', '存储'], [500, 'internal_error', '服务'],
] as const)('distinguishes managed errors %i %s', async (status, code, text) => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(Response.json({ error: { code, message: 'raw backend error' } }, { status })));
  const { host, click } = await mountDrawer();
  click('创建托管链接');
  await vi.waitFor(() => expect(host.querySelector('[role="alert"]')?.textContent).toContain(text));
  const message = host.querySelector('[role="alert"]')?.textContent;
  expect(message).not.toContain('raw backend error');
  if (status >= 500) expect(message).toContain('重试');
  else expect(message).not.toContain('稍后重试');
});

it('handles permanent owner lookup failures with no retry hint', async () => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(Response.json({ error: { code: 'url_not_allowed' } }, { status: 403 })));
  const { host, click } = await mountDrawer();
  click('查询状态');
  await vi.waitFor(() => expect(host.textContent).toContain('公网'));
  expect(host.textContent).not.toContain('稍后重试');
});

it('copies the checked token without changing the input or clearing its status', async () => {
  const { host, click } = await mountDrawer(true);
  const field = host.querySelector<HTMLInputElement>('#hosted-owner-token')!;
  field.value = '   fixture   ';
  field.dispatchEvent(new Event('input'));
  await nextTick();
  const request = vi.fn().mockResolvedValue(Response.json({ url: 'https://api.example/managed/test', lastResult: 'live' }));
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal('fetch', request);
  vi.stubGlobal('navigator', { clipboard: { writeText } });
  click('查询状态');
  await vi.waitFor(() => expect(host.querySelector('.hosted-state')).not.toBeNull());
  expect(JSON.parse(request.mock.calls[0][1].body).ownerToken).toBe('fixture');
  const state = host.querySelector('.hosted-state')!;
  const owner = state.querySelectorAll<HTMLButtonElement>('button')[1];
  owner.click();
  await vi.waitFor(() => expect(owner.textContent).toContain('已复制'));
  expect(writeText).toHaveBeenCalledWith('fixture');
  expect(field.value).toBe('   fixture   ');
  expect(host.querySelector('.hosted-state')).toBe(state);
  expect(request).toHaveBeenCalledTimes(1);
});

it('hides the owner copy action when a creation response contains only whitespace', async () => {
  const { host, click } = await mountDrawer();
  const url = 'https://api.example/managed/test';
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(Response.json({ url, ownerToken: ' \t ', expiresAt: 0 })));
  click('创建托管链接');
  await vi.waitFor(() => expect(host.querySelector('.hosted-state code')?.textContent).toBe(url));
  expect(host.querySelectorAll('.hosted-state button')).toHaveLength(1);
  expect(host.querySelector('.hosted-state')?.textContent).not.toContain('Owner Token');
});

it('does not copy an empty token between editing it and the next render', async () => {
  const { host, owner, writeText } = await mountCopyActions();
  const token = host.querySelector<HTMLInputElement>('#hosted-owner-token')!;
  token.value = '   ';
  token.dispatchEvent(new Event('input'));
  owner.click();
  await nextTick();
  expect(writeText).not.toHaveBeenCalled();
});
