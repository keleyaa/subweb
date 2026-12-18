import { expect, it, vi } from 'vitest';
import { readServerError, retryMessage } from '../src/lib/serverError';
import codes from './serverErrorCodes.json';

it.each([
  ['invalid_url', '链接无效'], ['rate_limited', '请求过于频繁'],
  ['turnstile_failed', '人机验证失败'], ['turnstile_timeout', '人机验证超时'],
  ['request_too_large', '请求过大'], ['origin_not_allowed', '访问域名'],
  ['invalid_regex', '正则表达式'], ['no_nodes', '没有可用节点'],
  ['alias_unavailable', '别名已被占用'], ['invalid_alias', '别名无效'], ['not_found', '未找到'],
])('translates %s ahead of the server message', async (code, hint) => {
  const res = Response.json({ error: { code, message: 'raw English message' } }, { status: 400 });
  const message = await readServerError(res, '失败');
  expect(message).toContain(hint);
  expect(message).not.toContain('raw English');
});

it('preserves strict DNS advice for short links', async () => {
  const res = Response.json({ error: { code: 'dns_incompatible' } }, { status: 422 });
  expect(await readServerError(res, '失败', true, 'short-link')).toContain('重新生成订阅链接后再生成短链');
});

it('understands Retry-After dates from non-JSON responses and ignores invalid delays', async () => {
  const now = vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2026-12-31T23:59:00Z'));
  try {
    const response = (retry: string, status = 503) => new Response('unavailable', {
      status, headers: { 'Retry-After': retry },
    });
    expect(await readServerError(response('Fri, 01 Jan 2027 00:00:01 GMT'), '失败')).toContain('2 分钟');
    expect(retryMessage(response('1', 429))).toContain('1 分钟');
    expect(retryMessage(response('120', 400))).toBe('');
    for (const retry of ['-1', '', '0', 'abc', 'Thu, 31 Dec 2026 23:00:00 GMT']) {
      expect(retryMessage(response(retry))).toContain('请稍后重试');
    }
  } finally {
    now.mockRestore();
  }
});

it.each([
  ['config_invalid', 'config contains no custom_proxy_group', '策略组'],
  ['config_invalid', 'group regex budget exceeded', '正则'],
  ['upstream_http_error', 'upstream responded with HTTP 500', '上游'],
  ['upstream_error', 'upstream failed', '上游'], ['upstream_timeout', 'upstream timed out', '超时'],
  ['parse_failed', 'upstream subscription could not be parsed', '解析'],
  ['response_too_large', 'response too large', '响应'],
  ['dns_non_public', 'resolved non-public IP', '公网地址'],
  ['regex_timeout', 'regex timeout', '正则'], ['dns_lookup_failed', 'DNS lookup failed', '域名'],
  ['url_not_allowed', 'non-public IP literal', '公网'], ['provider_unsupported', 'provider unsupported', '客户端直拉'],
  ['too_many_inflight', 'too many concurrent requests', '并发'],
])('localizes %s and omits raw server text', async (code, detail, hint) => {
  const res = Response.json({ error: { code, message: detail } }, { status: code === 'too_many_inflight' ? 429 : 400 });
  const result = await readServerError(res, '诊断失败');
  expect(result).toContain(hint);
  expect(result).not.toContain(detail);
});

it.each([
  ['node_incompatible', 'VLESS Vision 需要 TLS 或 REALITY', 'VLESS Vision 需要 TLS 或 REALITY'],
  ['node_incompatible', 'sing-box 无法同时启用 REALITY 和 ECH', 'REALITY 和 ECH'],
  ['rule_incompatible', '目标格式不能保留拒绝策略', '拒绝策略'],
  ['no_nodes', 'no usable nodes for target client (没有可用成员的策略组 "US")', '没有可用成员的策略组 "US"'],
  ['config_invalid', '策略组 "自动" 没有可用成员，已改为拒绝', '策略组 "自动"'],
  ['text_field_invalid', 'source fields cannot be represented by the target text format (没有可用成员的策略组 "JP"，影响 1 条规则)', '策略组 "JP"，影响 1 条规则'],
  ['unknown_code', 'Custom response', 'Custom response'],
])('shows actionable detail for %s', async (code, message, hint) => {
  const value = await readServerError(Response.json({ error: { code, message } }), '诊断失败');
  expect(value).toContain(hint);
  expect(value).not.toContain('no usable nodes');
  expect(value).not.toContain('source fields cannot');
});

it.each(['https://example.test/?token=private', 'Authorization: Bearer private', '<svg>private</svg>', 'private\nmessage', 'private' + 'a'.repeat(1000)])('does not echo sensitive or unbounded details (%#)', async message => {
  const res = Response.json({ error: { code: 'custom_error', message } });
  expect(await readServerError(res, '诊断失败')).not.toContain('private');
});

it('parses all HTTP date forms in UTC with case-insensitive names and rejects invalid dates', () => {
  const now = vi.spyOn(Date, 'now').mockReturnValue(Date.UTC(2026, 11, 31, 23, 59, 0));
  const message = (header: string) => retryMessage(new Response(null, { status: 429, headers: { 'Retry-After': header } }));
  try {
    for (const value of ['Fri, 01 Jan 2027 00:00:01 GMT', 'fri, 01 jan 2027 00:00:01 gmt', 'Friday, 01-Jan-27 00:00:01 GMT', 'FRIDAY, 01-JAN-27 00:00:01 gMt', 'Fri Jan  1 00:00:01 2027']) {
      expect(message(value), value).toContain('2 分钟');
    }
    for (const value of ['Fri, 31 Feb 2027 00:00:01 GMT', 'Fri, 01 Jan 2027 24:00:01 GMT', 'Friday, 01-Jan-99 00:00:01 GMT', 'Fri Dec 31 23:58:59 2026', 'Fri Jan 01 00:00:99 2027', '2027-01-01T00:00:01Z', '2.5', 'Infinity']) {
      expect(message(value), value).toContain('稍后重试');
    }
  } finally {
    now.mockRestore();
  }
});

it.each([
  ['node_incompatible', 'sing-box Hysteria2 需要有效的 obfs.type 和 obfs.password'],
  ['node_incompatible', 'singbox 不支持使用 token 的 TUIC v4 节点'],
  ['node_incompatible', 'Mihomo 节点的 password 类型或值无效，已跳过该节点'],
  ['config_invalid', '策略组 "' + 'NorthAmerica'.repeat(6) + '" 没有可用成员，已改为拒绝'],
  ['config_invalid', '策略组 "北美-' + 'NorthAmerica'.repeat(6) + '" 的字面成员已按节点重命名或过滤结果调整'],
  ['config_invalid', '没有可用成员的策略组 "' + 'Europe'.repeat(10) + '"、"' + 'US'.repeat(28) + '"'],
])('keeps actionable diagnostics in %s', async (code, message) => {
  expect(await readServerError(Response.json({ error: { code, message } }), '失败')).toContain(message);
});

it.each([
  'InternationalStreamingAndVideoPlatformsGroupMain/Media',
  '🇭🇰 ' + 'International'.repeat(5),
  String.raw`Video\"/Media\\` + 'Streaming'.repeat(6),
  '📺' + 'N'.repeat(95),
])('keeps Go-quoted group names with punctuation and emoji (%#)', async name => {
  const summary = '没有可用成员的策略组 "Short"、"' + name + '"';
  for (const code of ['config_invalid', 'no_nodes', 'text_field_invalid']) {
    const message = code === 'config_invalid' ? summary : 'no usable nodes for target client (' + summary + ')';
    const result = await readServerError(Response.json({ error: { code, message } }), '失败');
    expect(result).toContain(summary);
    expect(result).not.toContain('no usable nodes');
  }
});

it.each([
  '策略组 "A/Media" ' + 'Z'.repeat(60),
  '策略组 "A/Media token=private"',
  '策略组 "' + 'N'.repeat(97) + '"',
  '策略组 "A/' + 'N'.repeat(60),
  '策略组 "A/Media" token=private',
])('keeps the sensitive and unquoted-value filters active (%#)', async message => {
  const result = await readServerError(Response.json({ error: { code: 'config_invalid', message } }), '失败');
  expect(result).not.toContain('策略组 "');
  expect(result).not.toContain('private');
});

it('keeps field-only Hysteria errors inside a no_nodes reason', async () => {
  const message = 'no usable nodes for target client (Hysteria2 需要有效的 obfs.type 和 obfs.password)';
  const read = (detail: string) => readServerError(Response.json({ error: { code: 'no_nodes', message: detail } }), '失败');
  expect(await read(message)).toContain('obfs.type');
  expect(await read(message + ' password=private')).not.toContain('private');
});

it('bounds long Chinese diagnoses without dropping their useful part', async () => {
  const message = '没有可用成员的策略组 ' + Array(8).fill('"' + 'NodeGroup'.repeat(10) + '"').join('、');
  const value = await readServerError(Response.json({ error: { code: 'config_invalid', message } }), '失败');
  expect(value).toContain(message.slice(0, 350));
  expect(value.endsWith('…')).toBe(true);
  expect(value.length).toBeLessThan(580);
  const wrapped = await readServerError(Response.json({ error: { code: 'no_nodes', message: 'no usable nodes for target client (' + message + ')' } }), '失败');
  expect(wrapped).toContain(message.slice(0, 350));
  expect(wrapped).not.toContain('no usable nodes');
  expect(wrapped.endsWith('…')).toBe(true);
  const hidden = await readServerError(Response.json({ error: { code: 'config_invalid', message: message + ' token=private' } }), '失败');
  expect(hidden).not.toContain('NodeGroup');
});

it.each(['obfs.password=private', 'token: private', 'authorization Bearer private', 'api_key=private',
  'https://internal.example/private', 'private\u0000x', 'private' + 'X'.repeat(60),
  'obfs.password：private', '使用 token 的 TUIC v4 节点 password private'])('hides values in untrusted diagnostics (%#)', async suffix => {
  for (const code of ['node_incompatible', 'config_invalid', 'unknown']) {
    const message = '节点无效 ' + suffix;
    const value = await readServerError(Response.json({ error: { code, message } }), '失败');
    expect(value).not.toContain('private');
  }
});

it('localizes the actual backend error codes, including canceled requests', async () => {
  for (const code of codes) {
    const value = await readServerError(Response.json({ error: { code, message: 'request canceled' } }), 'fallback');
    expect(value, code).not.toContain('fallback');
    expect(value, code).toMatch(/\p{Script=Han}/u);
  }
});

it.each([
  'DNS 策略数量超过上限 4096',
  'DNS hosts 条目超过上限 20000',
  'DNS fake-ip-filter 条目超过上限 20000',
  'DNS 策略与解析器组合超过上限 16384',
  'DNS 策略展开内容超过上限 8388608 字节',
  '单个远程规则集条目超过上限 60000',
  '远程规则集合计条目超过上限 120000',
  'Clash payload 展开内容超过 4 MiB 上限',
  '远程规则集展开内容合计超过 32 MiB 上限',
])('keeps the specific conversion limit without unrelated group advice (%s)', async message => {
  expect(codes).toContain('config_invalid');
  const res = Response.json({ error: { code: 'config_invalid', message } }, { status: 400 });
  const text = await readServerError(res, '诊断失败');
  expect(text).toContain(message);
  expect(text).not.toContain('策略组');
});

it('keeps the detail privacy filter for conversion limit errors', async () => {
  const res = Response.json({
    error: { code: 'config_invalid', message: 'DNS 策略数量超过上限 4096 https://example.test/s?token=private' },
  }, { status: 400 });
  const text = await readServerError(res, '诊断失败');
  expect(text).not.toContain('private');
  expect(text).not.toContain('example.test');
});
