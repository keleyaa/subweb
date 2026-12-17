// @vitest-environment happy-dom
import { createApp, nextTick } from 'vue';
import { afterEach, expect, it, onTestFinished, vi } from 'vitest';
import App from '../src/App.vue';

afterEach(() => vi.unstubAllGlobals());

function studio(apiUrl = 'https://api.example.com') {
  vi.stubGlobal('__SUBWEB_CONFIG__', { apiUrl, shortLinksEnabled: true, customBackendEnabled: true });
  const request = vi.fn();
  vi.stubGlobal('fetch', request);
  const host = document.body.appendChild(document.createElement('div'));
  const app = createApp(App);
  app.mount(host);
  onTestFinished(() => {
    app.unmount();
    host.remove();
  });
  const input = (id: string, value: string) => {
    const field = host.querySelector<HTMLInputElement>(id)!;
    field.value = value;
    field.dispatchEvent(new Event('input'));
  };
  input('#src', 'https://source.example/sub');
  const generate = async () => {
    await nextTick();
    host.querySelector<HTMLButtonElement>('.btn.primary')!.click();
    await nextTick();
  };
  const button = (label: string) => Array.from(host.querySelectorAll('button')).find(el => el.textContent?.includes(label))!;
  return { host, input, request, generate, button };
}

it.each([
  ['生成短链', 429, 'rate_limited', '请求过于频繁', '121', 3],
  ['X 光诊断', 503, 'busy', '服务繁忙', '60', 1],
  ['生成短链', 503, 'short_capacity', '短链数量已达上限', '120', 2],
] as const)('localizes %s %i (%s) including retry time', async (action, status, code, reason, retry, minutes) => {
  const { host, request, generate, button } = studio();
  request.mockResolvedValue(Response.json({ error: { code, message: 'backend message' } }, {
    status, headers: { 'Retry-After': retry },
  }));
  await generate();
  button(action).click();
  await vi.waitFor(() => expect(host.querySelector('[role="alert"]')?.textContent).toContain(reason));
  expect(host.textContent).toContain(minutes + ' 分钟');
  expect(host.textContent).not.toContain('backend message');
});

it.each(['http://127.0.0.1:8999', 'http://localhost:8999'])('disables shortening only for a custom HTTP backend (%s)', async api => {
  const { host, input, request, generate, button } = studio('http://localhost:18080');
  input('#opt-api', api);
  await generate();
  expect(button('生成短链').disabled).toBe(true);
  expect(host.textContent).toContain('自定义后端生成短链需要 HTTPS');
  button('生成短链').click();
  expect(request).not.toHaveBeenCalled();
  for (const backend of ['https://custom.example.com', 'http://localhost:18080']) {
    input('#opt-api', backend);
    await generate();
    expect(button('生成短链').disabled).toBe(false);
    expect(host.textContent).not.toContain('自定义后端生成短链需要 HTTPS');
  }
});

it('previews regex errors without blocking generation or changing server syntax', async () => {
  const { host, input, request, generate, button } = studio();
  input('#opt-include', '(?i)hk');
  input('#opt-exclude', '[');
  await generate();
  for (const key of ['include', 'exclude']) {
    expect(host.querySelector('#opt-' + key + '-hint')?.textContent).toContain('以服务端校验为准');
  }
  request.mockResolvedValue(Response.json({ error: { code: 'invalid_regex' } }, { status: 400 }));
  button('X 光诊断').click();
  const query = new URL(request.mock.calls[0][0], 'https://api.example.com').searchParams;
  expect(query.get('include')).toBe('(?i)hk');
  expect(query.get('exclude')).toBe('[');
  await vi.waitFor(() => expect(host.querySelector('[role="alert"]')?.textContent).toContain('正则表达式'));
  input('#opt-include', '   ');
  input('#opt-exclude', '(?:HK|JP)');
  await nextTick();
  expect(host.querySelector('#opt-include-hint, #opt-exclude-hint')).toBeNull();
});

it.each(['https://1.1.1.1', 'https://bad_.example', 'https://localhost', 'https://custom.example/a//b', 'https://custom.example./'])('disables ineligible short targets before submitting %s', async api => {
  const { host, input, request, generate, button } = studio();
  input('#opt-api', api);
  await generate();
  expect(button('生成短链').disabled).toBe(true);
  expect(host.querySelector('#short-https-hint')?.textContent).toMatch(/域名|路径/);
  button('生成短链').click();
  expect(request).not.toHaveBeenCalled();
  input('#opt-api', 'https://ok.example/convert');
  await generate();
  expect(button('生成短链').disabled).toBe(false);
});

it('associates validation errors with the affected inputs and clears them on edit', async () => {
  const { host, input, request, generate } = studio();
  for (const [id, value, good] of [
    ['#src', 'https://127.0.0.1/test', 'https://source.example/sub'],
    ['#opt-api', 'https://user:sample@other.example', 'https://other.example'],
  ]) {
    input(id, value);
    await generate();
    const field = host.querySelector(id)!;
    expect(field.getAttribute('aria-invalid')).toBe('true');
    expect(field.getAttribute('aria-describedby')).toContain('conversion-error');
    input(id, good);
    await nextTick();
    expect(field.hasAttribute('aria-invalid')).toBe(false);
  }
  expect(request).not.toHaveBeenCalled();
});

it.each([
  ['node_incompatible', 'VLESS Vision 需要 TLS 或 REALITY', 'Vision 需要 TLS'],
  ['node_incompatible', 'sing-box 无法同时启用 REALITY 和 ECH', 'REALITY 和 ECH'],
  ['no_nodes', 'no usable nodes for target client (没有可用成员的策略组 "Main")', '策略组 "Main"'],
  ['rule_incompatible', '目标客户端无法保留第 1 条规则的 REJECT-DROP 拒绝策略', '第 1 条规则的 REJECT-DROP'],
])('renders the actionable part of a %s diagnosis', async (code, message, text) => {
  const { host, request, generate, button } = studio();
  request.mockResolvedValue(Response.json({ error: { code, message } }, { status: 422 }));
  await generate();
  button('X 光诊断').click();
  await vi.waitFor(() => expect(host.querySelector('[role="alert"]')?.textContent).toContain(text));
  expect(host.textContent).not.toContain('no usable nodes');
});

it('explains share list rules only for the active backend', async () => {
  const { host, button, input } = studio('https://api.example.com/base/');
  button('全部 14 个客户端').click();
  await nextTick();
  button('Shadowrocket').click();
  await nextTick();
  const remote = host.querySelector<HTMLButtonElement>('#opt-remote')!;
  remote.click();
  await nextTick();
  Array.from(document.querySelectorAll<HTMLElement>('[role="option"]')).find(el => el.textContent?.includes('自定义'))!.click();
  await nextTick();
  const field = remote.closest('.field')!;
  const builtin = '内置后端会下载并检查所选规则';
  expect(field.textContent).toContain(builtin);
  for (const api of ['https://custom.example.com', 'https://api.example.com/other']) {
    input('#opt-api', api);
    await nextTick();
    expect(field.textContent).not.toContain(builtin);
    expect(field.textContent).toContain('自定义后端');
  }
  input('#opt-api', 'invalid');
  await nextTick();
  expect(field.textContent).not.toContain(builtin);
  input('#opt-api', ' https://API.example.com:443/base ');
  await nextTick();
  expect(field.textContent).toContain(builtin);
  button('Mihomo').click();
  await nextTick();
  expect(field.textContent).not.toContain(builtin);
});
