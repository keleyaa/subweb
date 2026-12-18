import { expect, it } from 'vitest';
import { buildConversionUrl, isValidHttpUrl, normalizeBackendOrigin, parseSubscriptionSources, shortLinkIssue } from '../src/lib/url';

const api = 'https://api.example.com';
const base = { apiUrl: api, defaultApiUrl: api, target: 'clash', rawUrls: 'https://source.example/sub' };

it.each([
  'https://1.1.1.1/sub', 'https://[2606:4700:4700::1111]/sub',
  'https://source.example:/sub', 'https://name_with_underscores.example/sub',
  'https://source.example./sub', 'https://single/sub', 'https://-a.example/sub',
  'https://a-.example/sub', 'https://a.123/sub', 'https://a..example/sub',
  'https://source.example:0/sub', 'https://source.example:65536/sub',
  'https://source.example/sub#part', 'https://source.example/%9',
  'https://a.example/\\sub', 'https://%61.example/sub', 'https://@a.example/sub',
  'https://source.example/' + 'a'.repeat(4096), 'https://' + 'a'.repeat(64) + '.example/sub',
  'https://' + ('a'.repeat(63) + '.').repeat(4) + 'net/sub',
])('rejects unsupported provider URLs in the source field (%#)', rawUrls => {
  expect(buildConversionUrl({ ...base, rawUrls, providerMode: true })).toMatchObject({ ok: false, field: 'url' });
});

it.each([
  '127.0.0.1', '10.0.0.2', '192.168.1.1', '172.31.255.255', '100.64.0.1', '169.254.1.2',
  '168.63.129.16', '[::ffff:168.63.129.16]', '169.254.169.254', '100.100.100.200', '192.0.0.192',
  '192.0.0.1', '0.0.0.0', '192.0.2.10', '192.88.99.1', '198.18.1.2', '198.51.100.1',
  '203.0.113.1', '224.1.1.1', '254.0.0.2', '255.255.255.255', 'localhost', '127.1',
  '0x7f000001', '0177.0.0.1', '[::1]', '[::]', '[fc00::1]', '[fe80::1]', '[::ffff:1.1.1.1]',
  '[2001:db8::1]', '[2001:1ff::1]', '[2002::1]', '[2620:4f:8000::1]', '[3fff:fff::1]',
  '[ff02::1]', 'a.example\\other', 'a.example:', 'a.example%2fother',
])('checks both built-in fetch paths for %s', host => {
  const url = 'https://' + host + '/file';
  expect(buildConversionUrl({ ...base, rawUrls: url })).toMatchObject({ ok: false, field: 'url' });
  expect(buildConversionUrl({ ...base, remoteConfig: url })).toMatchObject({ ok: false, field: 'config' });
});

it.each(['1.1.1.1', '100.128.0.0', '168.63.129.15', '168.63.129.17', '172.32.0.1', '192.0.1.1', '198.20.0.1', '[2606:4700:4700::1111]', '[2001:200::1]', '[3fff:1000::1]', '[2620:4f:8001::1]', 'source.example'])('accepts routable built-in hosts %s', host => {
  const url = 'https://' + host + ':443/file';
  expect(buildConversionUrl({ ...base, rawUrls: url, remoteConfig: url }).ok).toBe(true);
});

it('preserves valid provider port boundaries, explicit query bytes and custom backend behavior', () => {
  for (const port of ['1', '00443', '65535']) {
    expect(buildConversionUrl({ ...base, providerMode: true, rawUrls: 'https://Source.Example:' + port + '/file?x=100%' }).ok).toBe(true);
  }
  const prefix = 'https://a.example/';
  expect(buildConversionUrl({ ...base, rawUrls: prefix + 'a'.repeat(4096 - prefix.length), providerMode: true }).ok).toBe(true);
  expect(buildConversionUrl({ ...base, apiUrl: 'https://other.example', rawUrls: 'http://localhost:8888/sub' }).ok).toBe(true);
  expect(buildConversionUrl({ ...base, rawUrls: 'https://user:sample@proxy.example:443' }).ok).toBe(true);
});

it.each([
  'https://other.example/not-sub', 'https://other.example/sub/', 'https://other.example/path//sub',
  'https://other.example/%2e%2e/sub', 'https://other.example/sub#test', 'https://other.example:/sub',
  'https://user:pass@other.example/sub', 'https://1.1.1.1/sub', 'http://localhost:8888/sub',
  'https://single/sub', 'https://bad_.example/sub', 'https://a.example./sub', 'https://a.example:0/sub',
  'https://other.example/sub?url=' + 'a'.repeat(8192),
])('disables invalid custom short-link target (%#)', value => {
  expect(shortLinkIssue(value, api)).toBeTruthy();
});

it('allows clean prefixes, rejects disabled external backends and keeps local built-in development', () => {
  expect(shortLinkIssue('https://other.example:8443/convert/sub?target=clash', api)).toBe('');
  expect(shortLinkIssue('https://other.example/sub', api, false)).toBeTruthy();
  expect(shortLinkIssue('http://localhost:18080/sub?target=clash', 'http://localhost:18080', false)).toBe('');
  expect(shortLinkIssue('https://API.example.com:0443/sub?target=clash', api, false)).toBe('');
});

it('accepts ASCII spaces in a custom backend path before and after URL serialization', () => {
  const endpoint = api + '/a b/sub';
  expect(shortLinkIssue(endpoint, api, true)).toBe('');
  expect(shortLinkIssue(endpoint, api, false)).toBeTruthy();
  for (const apiUrl of [api + '/a b', endpoint]) {
    const result = buildConversionUrl({ ...base, apiUrl });
    expect(result.ok).toBe(true);
    if (result.ok) {
      expect(result.url).toContain('/a%20b/sub');
      expect(shortLinkIssue(result.url, api, true)).toBe('');
    }
  }
  expect(buildConversionUrl({ ...base, rawUrls: 'https://source.example/a b' }).ok).toBe(false);
});

it.each([
  'https://api .example.com/sub', 'https://user@api.example.com/a b/sub',
  api + '/a b/sub?x=a b', api + '/a b/sub#', api + '/a%zz b/sub',
  api + '/a\tb/sub', api + '/a\nb/sub', api + '/a\u0000b/sub',
  api + ':0/a b/sub', api + ':99999/a b/sub', api + '/a b/../sub',
  api + '/a b/%2e%2e/sub', api + '/a b//sub',
])('limits raw spaces to the path and keeps short-link checks (%#)', value => {
  expect(shortLinkIssue(value, api, true)).toBeTruthy();
});

it.each([['\u0085', '%C2%85'], ['\u00a0', '%C2%A0'], ['\u3000', '%E3%80%80']])('accepts and counts Unicode path whitespace %s', (space, encoded) => {
  const prefix = 'https://other.example/a';
  const suffix = 'b/sub?x=';
  expect(shortLinkIssue(prefix + space + suffix, api)).toBe('');
  expect(shortLinkIssue(prefix + encoded + suffix, api)).toBe('');
  const result = buildConversionUrl({ ...base, apiUrl: prefix + space + 'b' });
  expect(result.ok && result.url).toContain(prefix + encoded + 'b/sub?');
  if (result.ok) expect(shortLinkIssue(result.url, api)).toBe('');
  expect(buildConversionUrl({ ...base, apiUrl: 'https://other' + space + '.example' }).ok).toBe(false);
  expect(buildConversionUrl({ ...base, rawUrls: prefix + space + 'b' }).ok).toBe(false);
  const expectedLength = (prefix + encoded + suffix).length;
  for (const size of [8191, 8192, 8193]) {
    const padding = 'a'.repeat(size - expectedLength);
    expect(shortLinkIssue(prefix + space + suffix + padding, api) === '').toBe(size <= 8192);
  }
});

it('identifies invalid path characters as a path problem', () => {
  for (const part of ['a\tb', 'a\nb', 'a\u0000b', 'a\\b']) {
    expect(shortLinkIssue(api + '/' + part + '/sub', api)).toContain('路径');
  }
});

it.each(['#HK', '#', '#本地 标签', '#100%'])('strips only local subscription labels %s', fragment => {
  const rawUrls = base.rawUrls + '?x=%23' + fragment;
  const result = buildConversionUrl({ ...base, rawUrls: rawUrls + '\ntrojan://fixture@p.example:443#HK' });
  expect(result.ok && new URL(result.url).searchParams.get('url')).toBe(base.rawUrls + '?x=%23|trojan://fixture@p.example:443#HK');
  expect(buildConversionUrl({ ...base, rawUrls, providerMode: true }).ok).toBe(false);
  expect(buildConversionUrl({ ...base, rawUrls, apiUrl: 'https://external.example' }).ok).toBe(false);
  for (const apiUrl of [api, 'https://external.example']) {
    expect(buildConversionUrl({ ...base, apiUrl, remoteConfig: base.rawUrls + fragment })).toMatchObject({ ok: false, field: 'config' });
  }
  expect(shortLinkIssue(api + '/sub' + fragment, api)).toBeTruthy();
  expect(shortLinkIssue(api + '/sub?x=%23', api)).toBe('');
});

it('checks the fetch URL length after removing a local subscription label', () => {
  const source = base.rawUrls.padEnd(4096, 'a');
  expect(buildConversionUrl({ ...base, rawUrls: source + '#HK' }).ok).toBe(true);
  expect(buildConversionUrl({ ...base, rawUrls: source + 'a#HK' }).ok).toBe(false);
});

it.each(['%FF', '%C3%28', '%E4%B8%AD', '%41'])('accepts escaped backend path bytes %s', part => {
  const result = buildConversionUrl({ ...base, apiUrl: api + '/' + part });
  expect(result.ok).toBe(true);
  if (result.ok) expect(shortLinkIssue(result.url, api, true)).toBe('');
});

it.each(['%zz', '%FF%z0', '%C3%28%', '%FF/%2e%2e', '%FF%2f', '%FF/%2Fchild'])('rejects invalid escapes or unclean paths alongside %s', part => {
  expect(shortLinkIssue(api + '/' + part + '/sub', api, true)).toBeTruthy();
});

// These spellings match TestShortLengthR33 and Go's net/url.EscapedPath.
it.each([
  ['|', '%7C'], ['%7C', '%7C'], ['[ab]', '[ab]'], ['a!%2F|', 'a%21/%7C'],
  ['中文', '%E4%B8%AD%E6%96%87'], ['x^y', 'x%5Ey'], ['%7c', '%7c'],
  ['%7C!', '%7C!'], ['|%2Fz', '%7C/z'], ['{}', '%7B%7D'],
  ['%FF', '%FF'], ['%C3%28', '%C3%28'], ['%FF中%41|', '%FF%E4%B8%ADA%7C'], ['a!%FF%2F|', 'a%21%FF/%7C'],
  ['a b', 'a%20b'], ['a%20b', 'a%20b'], ['a b!%2Fz', 'a%20b%21/z'],
])('matches short-link storage length for %s', (part, encoded) => {
  const prefix = 'https://other.example:0443/';
  const expected = prefix + encoded + '/sub?x=%27a%27';
  for (const size of [8191, 8192, 8193]) {
    const raw = prefix + part + "/sub?x='a'" + 'a'.repeat(size - expected.length);
    expect(shortLinkIssue(raw, api) === '').toBe(size <= 8192);
  }
});

it('distinguishes remote configuration port errors from fragments', () => {
  const port = buildConversionUrl({ ...base, remoteConfig: 'https://rules.example:8443/config.ini' });
  expect(port).toMatchObject({ ok: false, field: 'config', message: expect.stringContaining('443') });
  if (!port.ok) expect(port.message).not.toContain('片段');
  const fragment = buildConversionUrl({ ...base, remoteConfig: 'https://rules.example/config.ini#frag' });
  expect(fragment).toMatchObject({ ok: false, field: 'config', message: expect.stringContaining('不能包含片段') });
});

it('counts path escapes on the exact 8192-byte boundary', () => {
  const prefix = 'https://other.example/a|b/sub?url=';
  expect(shortLinkIssue(prefix.padEnd(8190, 'a'), api)).toBe('');
  expect(shortLinkIssue(prefix.padEnd(8191, 'a'), api)).toContain('8192');
});

it('associates filter and direct-fetch mode errors with the relevant controls', () => {
  for (const field of ['include', 'exclude']) {
    for (const value of ['字'.repeat(1366), 'a\u0001b']) {
      expect(buildConversionUrl({ ...base, [field]: value })).toMatchObject({ ok: false, field });
    }
  }
  expect(buildConversionUrl({ ...base, target: 'singbox', providerMode: true })).toMatchObject({ ok: false, field: 'target' });
  expect(buildConversionUrl({ ...base, list: true, providerMode: true })).toMatchObject({ ok: false, field: 'provider' });
});

it.each(['/a%zz', '/a%', '/%0', '/prefix%gg/../ok', '/%ff/bad%2G'])('rejects invalid backend path %s before generation', path => {
  const apiUrl = 'https://custom.example' + path;
  expect(isValidHttpUrl(apiUrl)).toBe(false);
  expect(normalizeBackendOrigin(apiUrl)).toBeNull();
  expect(buildConversionUrl({ ...base, apiUrl })).toMatchObject({ ok: false, field: 'api' });
});

it.each(['/a%2f', '/a%2Fb', '/%FF', '/%C3%28'])('preserves escaped backend bytes in %s', path => {
  const apiUrl = 'https://custom.example' + path;
  expect(isValidHttpUrl(apiUrl)).toBe(true);
  expect(normalizeBackendOrigin(apiUrl)).toBe(apiUrl);
  expect(buildConversionUrl({ ...base, apiUrl }).ok).toBe(true);
});

it.each(['x=%zz', 'x=%', 'x=%0', 'x=1;y=2', ';', 'x=1&%gg=ok', 'x=%20%q0'])('rejects only built-in short query %s', query => {
  expect(shortLinkIssue(api + '/sub?' + query, api, false)).toBeTruthy();
  expect(shortLinkIssue(api + '/prefix/sub?' + query, api)).toBe('');
  expect(shortLinkIssue('https://custom.example/sub?' + query, api)).toBe('');
});

it('keeps valid encoded built-in short queries and nested query text', () => {
  for (const query of ['x=%3B', 'x=1%3by%3D2', 'x=%25zz', 'x=%ff', '%26=%00&x=+', '']) {
    expect(shortLinkIssue(api + '/sub?' + query, api, false)).toBe('');
  }
  const rawUrls = base.rawUrls + '?x=%zz;y=2';
  expect(isValidHttpUrl(rawUrls)).toBe(true);
  const generated = buildConversionUrl({ ...base, rawUrls, include: 'a;b%' });
  expect(generated.ok).toBe(true);
  if (generated.ok) expect(shortLinkIssue(generated.url, api)).toBe('');
});

it.each(['\r', '\r\n', '\n', '\r\n\r', '| \t'])('splits sources at %j and keeps literal pipes inside a source', separator => {
  const first = base.rawUrls + '?x=a|b';
  const second = 'https://other.example/sub';
  const rawUrls = first + separator + second;
  const joined = base.rawUrls + '?x=a%7Cb|' + second;
  expect(parseSubscriptionSources(rawUrls)).toMatchObject({ ok: true, count: 2, joined });
  const result = buildConversionUrl({ ...base, rawUrls });
  expect(result.ok).toBe(true);
  if (result.ok) expect(new URL(result.url).searchParams.get('url')).toBe(joined);
});

it('leaves source and remote-config path validation to a custom conversion backend', () => {
  const apiUrl = 'https://custom.example';
  const rawUrls = 'https://source.example/%zz';
  const remoteConfig = 'https://rules.example/%zz';
  expect(buildConversionUrl({ ...base, apiUrl, rawUrls }).ok).toBe(true);
  expect(buildConversionUrl({ ...base, apiUrl, remoteConfig }).ok).toBe(true);
  expect(buildConversionUrl({ ...base, rawUrls })).toMatchObject({ ok: false, field: 'url' });
  expect(buildConversionUrl({ ...base, remoteConfig })).toMatchObject({ ok: false, field: 'config' });
});
