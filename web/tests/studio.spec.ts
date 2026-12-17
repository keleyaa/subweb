import { describe, expect, it } from 'vitest';
import { canEncodeQr, encodeQrMatrix, renderQrSvg } from '../src/lib/qrcode';
import {
  COMMON_TARGETS,
  EXTRA_TARGETS,
  TARGET_OPTIONS,
  buildClientDeepLink,
  findTargetOption,
  nextTargetIndex,
} from '../src/lib/targets';
import {
  buildConversionUrl,
  isValidHttpUrl,
  maskSensitiveUrl,
  parseSubscriptionSources,
  summarizeSources,
  supportsBuiltinInspection,
} from '../src/lib/url';

describe('Subweb Studio URL & target helpers', () => {
  it('offers diagnostics only for conversion URLs on the configured built-in endpoint', () => {
    expect(supportsBuiltinInspection('https://api.example.com/sub?target=clash', 'https://api.example.com')).toBe(true);
    expect(supportsBuiltinInspection('https://external.example/sub?target=clash', 'https://api.example.com')).toBe(false);
    expect(supportsBuiltinInspection('https://api.example.com/custom/sub?target=clash', 'https://api.example.com')).toBe(false);
    expect(supportsBuiltinInspection('', '')).toBe(false);
  });

  it('selects the nearest end for arrow navigation without a selected target', () => {
    expect(nextTargetIndex(-1, 1, 6)).toBe(0);
    expect(nextTargetIndex(-1, -1, 6)).toBe(5);
    expect(nextTargetIndex(0, -1, 6)).toBe(5);
    expect(nextTargetIndex(5, 1, 6)).toBe(0);
  });

  it('exposes 6 common targets and 8 extra targets', () => {
    expect(COMMON_TARGETS).toHaveLength(6);
    expect(EXTRA_TARGETS).toHaveLength(8);
    expect(TARGET_OPTIONS).toHaveLength(14);
    expect(findTargetOption('surge&ver=6').label).toBe('Surge 6');
  });

  it('validates HTTPS and loopback HTTP origins while rejecting credentials and control chars', () => {
    expect(isValidHttpUrl('https://api.example.com')).toBe(true);
    expect(isValidHttpUrl('https://api.example.com:0')).toBe(false);
    expect(isValidHttpUrl('http://localhost:0000')).toBe(false);
    expect(isValidHttpUrl('https://api.example.com:443')).toBe(true);
    expect(isValidHttpUrl('http://127.0.0.1:18080')).toBe(true);
    expect(isValidHttpUrl('http://example.com')).toBe(false);
    expect(isValidHttpUrl('https://user:pass@example.com')).toBe(false);
    expect(isValidHttpUrl('https://example.com/\nfoo')).toBe(false);
  });

  it('encodes ordinary spaces in node remarks and rejects whitespace in connection fields', () => {
    const parsed = parseSubscriptionSources('vless://uuid@example.com:443#US 01');
    expect(parsed).toEqual({ ok: true, joined: 'vless://uuid@example.com:443#US%2001', count: 1, hasNonHttpsUrl: false });
    expect(parseSubscriptionSources('vless://uuid@exa mple.com:443#US').ok).toBe(false);
    expect(parseSubscriptionSources('vless://uuid@example.com:443#US\t01').ok).toBe(false);
  });

  it('summarizes a single share link using the same normalized remark as validation', () => {
    const node = 'vless://11111111-1111-1111-1111-111111111111@example.com:443?security=tls';
    for (const [remark, encoded] of [['HK 01', 'HK%2001'], ['HK 01|香港', 'HK%2001%7C香港'], ['HK%2001', 'HK%2001']]) {
      const raw = node + '#' + remark;
      expect(parseSubscriptionSources(raw)).toMatchObject({
        ok: true, count: 1, joined: node + '#' + encoded,
      });
      expect(summarizeSources(raw)).toBe('1 条 vless 节点');
    }
  });

  it('parses multi-line subscription URLs and inline proxy URIs', () => {
    const res = parseSubscriptionSources(
      'https://airport.example.com/sub?token=abc\nvless://uuid@example.com:443?security=reality#US\nhy://example.com:443?auth=pw#HY1',
    );
    expect(res.ok).toBe(true);
    if (res.ok) {
      expect(res.count).toBe(3);
      expect(res.joined).toContain('|vless://');
      expect(res.joined).toContain('|hy://');
    }
    expect(parseSubscriptionSources('snell://example.com:443').ok).toBe(false);
  });

  it('summarizes valid sources and flags a plaintext proxy without exposing credentials', () => {
    const raw = 'https://a.example/sub | http://user:pass@proxy.example:8080#Fixture';
    expect(parseSubscriptionSources(raw)).toMatchObject({ ok: true, count: 2, hasNonHttpsUrl: true });
    expect(summarizeSources(raw)).toBe('已识别 2 条源');
    expect(summarizeSources('http://user:pass@proxy.example:8080#Fixture')).toBe('1 条 HTTP 代理节点');
    expect(summarizeSources('https://user:pass@proxy.example:443')).toBe('1 条 HTTPS 代理节点');
    expect(parseSubscriptionSources('https://user:pass@proxy.example:443')).toMatchObject({ ok: true, hasNonHttpsUrl: false });
    expect(parseSubscriptionSources('https://a.example/sub')).toMatchObject({ ok: true, hasNonHttpsUrl: false });
  });

  it('accepts whitespace next to a vertical bar separating source addresses', () => {
    for (const raw of ['https://a.example/x | https://b.example/y', 'https://a.example/x|\thttps://b.example/y']) {
      expect(parseSubscriptionSources(raw)).toMatchObject({
        ok: true, count: 2, joined: 'https://a.example/x|https://b.example/y',
      });
    }
  });

  it('preserves literal vertical bars in subscription URLs', () => {
    expect(parseSubscriptionSources('https://example.com/a|b?x=c|d')).toMatchObject({ ok: true, count: 1, joined: 'https://example.com/a%7Cb?x=c%7Cd' });
    expect(parseSubscriptionSources('https://example.com/a|b\nhttps://second.example/sub')).toMatchObject({ ok: true, count: 2, joined: 'https://example.com/a%7Cb|https://second.example/sub' });
    expect(parseSubscriptionSources('https://example.com/a|https://second.example/sub')).toMatchObject({ ok: true, count: 2 });
  });

  it('enforces the server source count and UTF-8 regex byte limits', () => {
    const source = 'https://example.com/sub';
    expect(parseSubscriptionSources(Array(10).fill(source).join('\n')).ok).toBe(true);
    expect(parseSubscriptionSources(Array(11).fill(source).join('\n')).ok).toBe(false);
    const params = { rawUrls: source, target: 'clash', apiUrl: 'https://api.example.com' };
    expect(buildConversionUrl({ ...params, include: '中'.repeat(1365) }).ok).toBe(true);
    expect(buildConversionUrl({ ...params, include: '中'.repeat(1366) }).ok).toBe(false);
  });

  it('omits blank include and exclude from the conversion URL', () => {
    for (const space of ['   ', '\t ', '\u3000\u00a0', '\ufeff']) {
      const result = buildConversionUrl({
        rawUrls: 'https://example.com/sub',
        target: 'clash',
        apiUrl: 'https://api.example.com',
        include: space,
        exclude: space,
      });
      expect(result.ok).toBe(true);
      if (result.ok) {
        const params = new URL(result.url).searchParams;
        expect(params.has('include') || params.has('exclude')).toBe(false);
      }
    }
  });

  it('preserves spaces that are part of node filter expressions', () => {
    const res = buildConversionUrl({
      rawUrls: 'https://example.com/sub',
      target: 'clash',
      apiUrl: 'https://api.example.com',
      include: 'Hong Kong ',
      exclude: ' Test',
    });
    expect(res.ok).toBe(true);
    if (res.ok) {
      const params = new URL(res.url).searchParams;
      expect(params.get('include')).toBe('Hong Kong ');
      expect(params.get('exclude')).toBe(' Test');
    }
  });

  it('builds /sub URLs with preserve default, rule_set, and provider mode', () => {
    const res = buildConversionUrl({
      rawUrls: 'https://airport.example.com/sub?token=secret',
      target: 'clash',
      apiUrl: 'https://api.example.com/',
      preserve: true,
      ruleSet: true,
      providerMode: true,
      include: '(?!过期).*',
    });
    expect(res.ok).toBe(true);
    if (res.ok) {
      expect(res.url).toContain('https://api.example.com/sub?target=clash&url=');
      expect(res.url).toContain('rule_set=1');
      expect(res.url).toContain('mode=provider');
      expect(res.url).not.toContain('preserve=0');
    }
  });

  it('only requests rule providers for supported full profiles with built-in rules', () => {
    const params = { rawUrls: 'https://source.example/sub', apiUrl: 'https://api.example', ruleSet: true };
    for (const { value: target } of TARGET_OPTIONS) {
      for (const options of [{}, { list: true }, { remoteConfig: 'https://rules.example/custom.ini' }]) {
        const result = buildConversionUrl({ ...params, target, ...options });
        if (!result.ok) throw new Error(result.message);
        const supported = ['clash', 'stash', 'singbox'].includes(target) && !options.list && !options.remoteConfig;
        expect(new URL(result.url).searchParams.has('rule_set'), target).toBe(supported);
      }
    }
  });

  it('includes strict DNS only when requested', () => {
    const params = { rawUrls: 'https://airport.example.com/sub', target: 'singbox', apiUrl: 'https://api.example.com' };
    const enabled = buildConversionUrl({ ...params, strict: true });
    const disabled = buildConversionUrl({ ...params, strict: false });
    expect(enabled.ok && new URL(enabled.url).searchParams.get('strict')).toBe('1');
    expect(disabled.ok && new URL(disabled.url).searchParams.has('strict')).toBe(false);
  });

  it('keeps custom backend paths and rejects empty query or fragment delimiters', () => {
    const params = { rawUrls: 'https://airport.example.com/sub', target: 'clash' };
    for (const apiUrl of ['https://api.example.com?', 'https://api.example.com/prefix/#']) {
      expect(buildConversionUrl({ ...params, apiUrl })).toMatchObject({ ok: false, field: 'api' });
    }
    const res = buildConversionUrl({ ...params, apiUrl: 'https://API.example.com:443/prefix/' });
    expect(res.ok).toBe(true);
    if (res.ok) {
      expect(new URL(res.url).pathname).toBe('/prefix/sub');
      expect(res.api).toBe('https://api.example.com/prefix');
    }
  });

  it('rejects provider input combinations the server cannot render', () => {
    const params = { rawUrls: 'https://first.example.com/sub', apiUrl: 'https://api.example.com', providerMode: true };
    expect(buildConversionUrl({ ...params, target: 'singbox' }).ok).toBe(false);
    expect(buildConversionUrl({ ...params, target: 'clash', list: true }).ok).toBe(false);
    expect(buildConversionUrl({ ...params, target: 'stash', rawUrls: 'ss://test@example.com:443' }).ok).toBe(false);
    expect(buildConversionUrl({ ...params, target: 'surge&ver=6', rawUrls: `${params.rawUrls}\nhttps://second.example.com/sub` }).ok).toBe(false);
  });

  it('enforces defaultApiUrl when customBackendEnabled is false', () => {
    const res = buildConversionUrl({
      rawUrls: 'https://airport.example.com/sub',
      target: 'clash',
      apiUrl: 'https://evil.example.org',
      defaultApiUrl: 'https://api.example.com',
      customBackendEnabled: false,
    });
    expect(res.ok).toBe(true);
    if (res.ok) {
      expect(res.api).toBe('https://api.example.com');
    }
  });

  it('checks built-in backend fetch restrictions without restricting custom backends', () => {
    const api = 'https://api.example.com';
    const params = { target: 'clash', apiUrl: api, defaultApiUrl: api };
    expect(buildConversionUrl({ ...params, rawUrls: 'https://source.example/sub#section' }).ok).toBe(true);
    expect(buildConversionUrl({ ...params, rawUrls: 'https://source.example/100%' }).ok).toBe(false);
    expect(buildConversionUrl({ ...params, rawUrls: 'https://source.example/%aG' }).ok).toBe(false);
    expect(buildConversionUrl({ ...params, rawUrls: 'https://source.example/%aG/../sub' }).ok).toBe(false);
    expect(buildConversionUrl({ ...params, rawUrls: 'https://source.example/sub?token=100%' }).ok).toBe(true);
    expect(buildConversionUrl({ ...params, rawUrls: 'https://source.example/sub?token=%25' }).ok).toBe(true);
    expect(buildConversionUrl({ ...params, rawUrls: 'https://source.example./sub' }).ok).toBe(false);
    expect(buildConversionUrl({ ...params, rawUrls: 'https://source.example/sub', remoteConfig: 'https://rules.example./config.ini' }).ok).toBe(false);
    expect(buildConversionUrl({ ...params, rawUrls: 'https://source.example:8443/sub' }).ok).toBe(false);
    expect(buildConversionUrl({ ...params, rawUrls: `https://source.example/${'a'.repeat(4096)}` }).ok).toBe(false);
    expect(buildConversionUrl({ ...params, rawUrls: 'https://source.example:8443/sub', providerMode: true }).ok).toBe(true);
    expect(buildConversionUrl({ ...params, rawUrls: 'https://source.example/sub', remoteConfig: 'https://rules.example:8443/config.ini' }).ok).toBe(false);
    expect(buildConversionUrl({ ...params, rawUrls: 'https://source.example/sub', remoteConfig: 'https://rules.example/config.ini#part' }).ok).toBe(false);
    expect(buildConversionUrl({ ...params, rawUrls: 'http://127.0.0.1:8080/sub' }).ok).toBe(false);
    expect(buildConversionUrl({ ...params, rawUrls: 'https://source.example/sub', remoteConfig: 'http://localhost:8080/config.ini' }).ok).toBe(false);
    expect(buildConversionUrl({ ...params, apiUrl: 'https://other.example', rawUrls: 'https://source.example:8443/sub' }).ok).toBe(true);
    expect(buildConversionUrl({ ...params, apiUrl: 'https://other.example', rawUrls: 'https://source.example./sub' }).ok).toBe(true);
    expect(buildConversionUrl({ ...params, apiUrl: 'https://other.example', rawUrls: 'https://source.example/sub?token=100%' }).ok).toBe(true);
    expect(buildConversionUrl({ ...params, apiUrl: 'https://other.example', rawUrls: 'http://127.0.0.1:8080/sub' }).ok).toBe(true);
  });

  it('requires explicit authentication in HTTP proxy share links', () => {
    const api = 'https://api.example.com';
    const params = { target: 'clash', apiUrl: api, defaultApiUrl: api };
    for (const source of ['https://user:pass@proxy.example:443', 'http://user:pass@proxy.example:8080#Fixture']) {
      expect(buildConversionUrl({ ...params, rawUrls: source }).ok).toBe(true);
      expect(buildConversionUrl({ ...params, rawUrls: source, providerMode: true }).ok).toBe(false);
    }
    for (const raw of ['http://proxy.example:8080', 'http://proxy.example:8080#Fixture']) {
      const parsed = parseSubscriptionSources(raw);
      expect(parsed.ok).toBe(false);
      if (!parsed.ok) expect(parsed.error).toContain('需要认证信息');
    }
    expect(parseSubscriptionSources('http://localhost:8080').ok).toBe(true);
    expect(buildConversionUrl({ ...params, rawUrls: 'https://source.example/sub' }).ok).toBe(true);
    expect(buildConversionUrl({ ...params, rawUrls: 'https://user:pass@source.example:443/sub' }).ok).toBe(false);
  });

  it('validates custom rules for URI targets and skips them for explicit full-target lists', () => {
    const api = 'https://api.example.com';
    const params = { rawUrls: 'trojan://fixture@proxy.example:443#Node', apiUrl: api, defaultApiUrl: api, isManualRemoteConfig: true, remoteConfig: 'invalid', ruleSet: true };
    const list = buildConversionUrl({ ...params, target: 'clash', list: true });
    expect(list.ok && !new URL(list.url).searchParams.has('config')).toBe(true);
    for (const target of ['mixed', 'quan', 'shadowrocket', 'v2rayn', 'v2rayng']) {
      expect(buildConversionUrl({ ...params, target }).ok).toBe(false);
      const remoteConfig = 'https://rules.example/custom.ini';
      const result = buildConversionUrl({ ...params, target, list: true, remoteConfig });
      expect(result.ok).toBe(true);
      if (result.ok) {
        expect(new URL(result.url).searchParams.get('config')).toBe(remoteConfig);
        expect(new URL(result.url).searchParams.has('rule_set')).toBe(false);
      }
    }
    expect(buildConversionUrl({ ...params, target: 'clash' }).ok).toBe(false);
    expect(buildConversionUrl({ ...params, target: 'mixed', apiUrl: 'https://custom.example' }).ok).toBe(false);
  });

  it('uses the configured byte limit for encoded built-in requests', () => {
    const api = 'https://api.example.com';
    const params = {
      rawUrls: 'https://source.example/sub', target: 'clash', apiUrl: api, defaultApiUrl: api,
      include: '中'.repeat(20),
    };
    const built = buildConversionUrl(params);
    expect(built.ok).toBe(true);
    if (!built.ok) throw new Error('expected a conversion URL');
    const bytes = new URL(built.url).search.slice(1).length;
    expect(buildConversionUrl({ ...params, conversionMaxRequestBytes: bytes }).ok).toBe(true);
    expect(buildConversionUrl({ ...params, conversionMaxRequestBytes: bytes - 1 }).ok).toBe(false);
    expect(buildConversionUrl({ ...params, apiUrl: 'https://other.example', conversionMaxRequestBytes: 1 }).ok).toBe(true);
  });

  it('masks sensitive query parameters and managed tokens', () => {
    const masked = maskSensitiveUrl(
      'https://api.example.com/sub?target=clash&url=https%3A%2F%2Fsecret.example.com&token=xyz',
    );
    expect(masked).toContain('url=••••');
    expect(masked).toContain('token=••••');
    expect(masked).not.toContain('secret.example.com');

    const managed = maskSensitiveUrl('https://api.example.com/managed/0123456789abcdef0123456789abcdef');
    expect(managed).toBe('https://api.example.com/managed/••••');
  });

  it('generates native client deep links for major clients', () => {
    const sub = 'https://api.example.com/sub?target=clash&url=https%3A%2F%2Fa.example.com';
    expect(buildClientDeepLink('clash', sub)?.href).toMatch(/^clash:\/\/install-config\?url=/);
    expect(buildClientDeepLink('singbox', sub)?.href).toMatch(/^sing-box:\/\/import-remote-profile\?url=/);
    expect(buildClientDeepLink('surge&ver=6', sub)?.href).toMatch(/^surge:\/\/\/install-config\?url=/);
    expect(buildClientDeepLink('shadowrocket', sub)?.href).toMatch(/^shadowrocket:\/\/add\/sub:\/\//);
    expect(buildClientDeepLink('quanx', sub)).toBeNull();
    expect(buildClientDeepLink('loon', sub)).toBeNull();
    expect(buildClientDeepLink('quanx', `${sub}&list=true`)?.href).toMatch(/^quantumult-x:\/\/\/add-resource\?remote-resource=/);
    expect(buildClientDeepLink('loon', `${sub}&list=true`)?.href).toMatch(/^loon:\/\/import\?nodelist=/);
    expect(buildClientDeepLink('clash', `${sub}&list=true`)).toBeNull();
    expect(buildClientDeepLink('singbox', `${sub}&list=true`)).toBeNull();
    expect(buildClientDeepLink('loon', `${sub}&list=1`)?.href).toMatch(/^loon:\/\/import\?nodelist=/);
    expect(buildClientDeepLink('quanx', `${sub}&list=TRUE`)?.href).toMatch(/^quantumult-x:\/\/\/add-resource\?remote-resource=/);
    expect(buildClientDeepLink('singbox', `${sub}&list=0`)?.href).toMatch(/^sing-box:\/\/import-remote-profile\?url=/);
    expect(buildClientDeepLink('clash', 'javascript:alert(1)')).toBeNull();
  });

  it('detects QR byte capacity without generating a matrix', () => {
    expect(canEncodeQr('a'.repeat(858))).toBe(true);
    expect(canEncodeQr('a'.repeat(859))).toBe(false);
    expect(canEncodeQr('中'.repeat(285))).toBe(true);
    expect(canEncodeQr('中'.repeat(286))).toBe(false);
  });

  it('marks non-ASCII byte-mode QR content as UTF-8', () => {
    const { modules, size } = encodeQrMatrix('中');
    const formatBits = [...Array(6).keys()].reduce((bits, i) => bits | (Number(modules[i][8]) << i), 0) |
      (Number(modules[7][8]) << 6) | (Number(modules[8][8]) << 7) | (Number(modules[8][7]) << 8) |
      [...Array(6).keys()].reduce((bits, i) => bits | (Number(modules[8][5 - i]) << (9 + i)), 0);
    const mask = ((formatBits ^ 0x5412) >> 10) & 7;
    const maskBit = (r: number, c: number): boolean => {
      switch (mask) {
        case 0: return (r + c) % 2 === 0;
        case 1: return r % 2 === 0;
        case 2: return c % 3 === 0;
        case 3: return (r + c) % 3 === 0;
        case 4: return (Math.floor(r / 2) + Math.floor(c / 3)) % 2 === 0;
        case 5: return (r * c) % 2 + (r * c) % 3 === 0;
        case 6: return ((r * c) % 2 + (r * c) % 3) % 2 === 0;
        default: return ((r + c) % 2 + (r * c) % 3) % 2 === 0;
      }
    };
    const firstBits = Array.from({ length: 12 }, (_, i) => {
      const r = size - 1 - Math.floor(i / 2);
      const c = size - 1 - (i % 2);
      return Number(modules[r][c] !== maskBit(r, c));
    }).join('');
    expect(firstBits).toBe('011100011010'); // ECI mode and assignment number 26
    expect(encodeQrMatrix(`${'a'.repeat(15)}é`).version).toBe(2);
  });

  it('renders pure local ISO 18004 QR SVG without network calls', () => {
    const text = 'https://s.example.com/abc1234';
    const matrix = encodeQrMatrix(text);
    expect(matrix.version).toBeGreaterThanOrEqual(1);
    expect(matrix.size).toBe(17 + matrix.version * 4);
    const svg = renderQrSvg(text);
    expect(svg.startsWith('<svg ')).toBe(true);
    expect(svg).toContain('</svg>');
    expect(svg).not.toContain('<image');
    expect(svg).not.toContain('s.example.com');
  });
});
