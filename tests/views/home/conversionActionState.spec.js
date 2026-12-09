import { describe, expect, it } from 'vitest';
import {
  createConversionInputKey,
  formatUrlsLabel,
  getSubLink,
  hasCurrentConversionResult,
  hasCurrentShortUrlResult,
  matchesConversionInput,
  normalizeLinks,
  prepareConversion,
  regexCheck,
} from '../../../src/views/home/index.js';

const input = {
  urls: 'https://subscription.example.test/a\nhttps://subscription.example.test/b',
  api: 'https://api.ml1.one/',
  target: 'clash',
  remoteConfig: '',
  isShowMoreConfig: false,
  moreConfig: {
    include: '',
    exclude: '',
    emoji: true,
    udp: true,
    sort: false,
    scv: false,
    list: false,
  },
};

describe('conversion action state', () => {
  it('accepts HTTPS URLs and HTTP loopback URLs only', () => {
    expect(regexCheck('https://api.example.test/path?value=1')).toBe(true);
    expect(regexCheck('http://127.0.0.1:25500')).toBe(true);
    expect(regexCheck('http://localhost:25500')).toBe(true);
    expect(regexCheck('http://api.example.test')).toBe(false);
    expect(regexCheck('prefixhttps://api.example.test')).toBe(false);
    expect(regexCheck('javascript:alert(1)')).toBe(false);
    expect(regexCheck('https://user:password@api.example.test')).toBe(false);
    expect(regexCheck('https://')).toBe(false);
  });

  it('normalizes Windows line endings, surrounding whitespace, and blank lines in subscription input', () => {
    const unixInput = { ...input, urls: input.urls };
    const windowsInput = { ...input, urls: input.urls.replaceAll('\n', '\r\n') };
    const paddedInput = {
      ...input,
      urls: '\n  https://subscription.example.test/a  \r\n\r\n  https://subscription.example.test/b \n\n',
    };

    expect(createConversionInputKey(windowsInput)).toBe(createConversionInputKey(unixInput));
    expect(createConversionInputKey(paddedInput)).toBe(createConversionInputKey(unixInput));
    expect(normalizeLinks(paddedInput.urls)).toBe(
      'https://subscription.example.test/a|https://subscription.example.test/b'
    );
  });

  it('rejects empty, whitespace-only, and blank-line subscription inputs', () => {
    for (const blankUrls of ['', '   ', '\n\n', '  \r\n\t  ', null, undefined]) {
      expect(
        prepareConversion({
          ...input,
          urls: blankUrls,
          apiUrl: input.api,
          isShowManualApiUrl: false,
          isShowRemoteConfig: false,
        })
      ).toEqual({ ok: false, error: 'missingUrls' });
    }
  });

  it('formats subscription sentence labels without leaking node URI payloads or raw unparsed text', () => {
    expect(formatUrlsLabel('')).toBe('粘贴订阅链接');
    expect(formatUrlsLabel('   \r\n  \n ')).toBe('粘贴订阅链接');
    expect(formatUrlsLabel('https://sub.example.test/feed?token=secret')).toBe('sub.example.test 的订阅');
    expect(formatUrlsLabel('https://very-long-subdomain.subscription.example.test/feed')).toBe('example.test 的订阅');

    const vmessPayload = 'eyJ2IjoiMiIsImFkZCI6IjEuMi4zLjQiLCJpZCI6IjExMTExMTExLWFiY2QtMTIzNCJ9';
    const vmessLabel = formatUrlsLabel(`vmess://${vmessPayload}`);
    expect(vmessLabel).toBe('1 条 vmess 节点');
    expect(vmessLabel).not.toContain(vmessPayload);

    const ssrPayload = 'MS4yLjMuNDo0NDM6b3JpZ2luOmFlcy0yNTYtY2ZiOnBsYWluOmRHVnpkQQ==';
    expect(formatUrlsLabel(`SSR://${ssrPayload}`)).toBe('1 条 ssr 节点');
    expect(formatUrlsLabel('vless://01234567-89ab-cdef-0123-456789abcdef@node.example.test:443#hk')).toBe(
      '1 条 vless 节点'
    );
    expect(formatUrlsLabel('ss://YWVzLTI1Ni1nY206cGFzc3dvcmQ=@node.example.test:8388')).toBe('1 条 ss 节点');
    expect(formatUrlsLabel('hysteria2://secret-auth@node.example.test:443')).toBe('1 条 hysteria2 节点');
    expect(formatUrlsLabel(`vmess://${vmessPayload}\n\nhttps://sub.example.test/a\n`)).toBe('这 2 条订阅');

    const rawGarbage = 'unparsed-secret-credential-without-dots-or-scheme-that-is-very-long';
    const garbageLabel = formatUrlsLabel(rawGarbage);
    expect(garbageLabel).toBe('当前输入');
    expect(garbageLabel).not.toContain('secret');
  });

  it('joins service paths before existing query parameters and removes URL fragments', () => {
    expect(
      getSubLink(
        'https://subscription.example.test/token',
        'https://api.example.test/base/?token=abc#fragment',
        'clash',
        '',
        false,
        input.moreConfig
      )
    ).toBe(
      'https://api.example.test/base/sub?token=abc&target=clash&url=https%3A%2F%2Fsubscription.example.test%2Ftoken'
    );
  });

  it('rejects malformed manual remote configuration URLs', () => {
    expect(
      prepareConversion({
        ...input,
        apiUrl: input.api,
        isShowManualApiUrl: false,
        isShowRemoteConfig: true,
        remoteConfig: 'not-a-complete-url',
      })
    ).toEqual({ ok: false, error: 'invalidRemoteConfig' });
  });

  it('keeps a result current only while its URL-affecting input is unchanged', () => {
    const conversionKey = createConversionInputKey(input);
    const result = {
      subUrl: 'https://api.ml1.one/sub?target=clash',
      conversionKey,
    };

    expect(createConversionInputKey({ ...input, api: 'https://api.ml1.one' })).toBe(conversionKey);
    expect(hasCurrentConversionResult(result, input)).toBe(true);
    expect(hasCurrentConversionResult(result, { ...input, target: 'v2ray' })).toBe(false);
    expect(hasCurrentConversionResult(result, { ...input, urls: 'https://subscription.example.test/c' })).toBe(false);
  });

  it('rejects an asynchronous short-link response when its captured input is no longer current', () => {
    const conversionKey = createConversionInputKey(input);

    expect(matchesConversionInput(conversionKey, input)).toBe(true);
    expect(matchesConversionInput(conversionKey, { ...input, target: 'v2ray' })).toBe(false);
  });

  it('makes the short-link action copyable only for the current conversion result', () => {
    const conversionKey = createConversionInputKey(input);
    const result = {
      subUrl: 'https://api.ml1.one/sub?target=clash',
      shortUrl: 'https://ml1.one/example',
      conversionKey,
      shortUrlConversionKey: conversionKey,
    };

    expect(hasCurrentShortUrlResult(result, input)).toBe(true);
    expect(hasCurrentShortUrlResult(result, { ...input, target: 'singbox' })).toBe(false);
    expect(hasCurrentShortUrlResult({ ...result, shortUrlConversionKey: 'old' }, input)).toBe(false);
  });
});
