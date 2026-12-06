import { describe, expect, it } from 'vitest';
import { createDirectConfig, getDirectTarget, getOriginalUrl } from '../../../src/features/conversion/directImport';

const source = 'https://source.example.test/sub?z=a%2Fb&token=synthetic%2Cvalue&z=2';

describe('original subscription and direct config', () => {
  it('copies a single original URL without normalizing its path or query', () => {
    expect(getOriginalUrl(` \n ${source}\r\n `)).toBe(source);
  });

  it.each([
    '', 'https://first.example.test\nhttps://second.example.test', `${source}|${source}`,
    'ss://synthetic@host.example.test', 'http://localhost/test', 'https:source.example.test',
    'https://user:pass@source.example.test/', 'https://source.example.test/#token',
    'https://source.example.test/a b', 'https://source.example.test/a\tb',
    'https://source.example.test/a\\path', 'https://source.example.test/a%0aRule',
    'https://source.example.test/%oops',
  ])('rejects ambiguous, multiple, or unsafe input: %s', (input) => {
    expect(getOriginalUrl(input)).toBe('');
    expect(createDirectConfig('stash', input)).toBeNull();
  });

  it.each(['shadowrocket', 'singbox', 'v2rayn', 'mixed', 'surge&ver=4', '__proto__'])('provides no wrapper for %s', (target) => {
    expect(getDirectTarget(target)).toBeNull();
    expect(createDirectConfig(target, source)).toBeNull();
  });

  it.each([
    ['clash', 'subweb-mihomo.yaml', 'proxy-providers:', 'use: [Subweb-Source]', 'MATCH,Subweb'],
    ['stash', 'subweb-stash.yaml', 'proxy-providers:', 'use: [Subweb-Source]', 'MATCH,Subweb'],
    ['loon', 'subweb-loon.conf', '[Remote Proxy]', 'Subweb = select,DIRECT,Subweb-Source', 'FINAL,Subweb'],
    ['quanx', 'subweb-quantumult-x.conf', '[server_remote]', 'resource-tag-regex=^Subweb-Source$', 'final,Subweb'],
    ['surge&ver=6', 'subweb-surge6.conf', '[Proxy Group]', 'policy-path=', 'FINAL,Subweb'],
    ['surfboard', 'subweb-surfboard.conf', '[Proxy Group]', 'policy-path=', 'FINAL,Subweb'],
  ])('generates %s with one remote reference and a selectable group', (target, filename, section, group, rule) => {
    const config = createDirectConfig(target, source);
    expect(config.filename).toBe(filename);
    expect(config.content.split(source)).toHaveLength(2);
    for (const marker of [section, group, rule]) expect(config.content).toContain(marker);
    expect(config.content).not.toMatch(/MANAGED-CONFIG|\/short-api\/|\/managed\//u);
  });

  it('lets clients derive the provider cache path from each original URL', () => {
    for (const target of ['clash', 'stash']) expect(createDirectConfig(target, source)?.content).not.toMatch(/^\s*path:/mu);
  });

  it('rejects literal delimiters in line-based files without rewriting the original', () => {
    const url = 'https://source.example.test/sub?token=a,b;z';
    expect(getOriginalUrl(url)).toBe(url);
    expect(createDirectConfig('stash', url)?.content).toContain(`url: "${url}"`);
    for (const target of ['loon', 'quanx', 'surge&ver=6', 'surfboard']) expect(createDirectConfig(target, url)).toBeNull();
  });

  it.each(['127.0.0.1', '[::1]', 'localhost', 'printer.local', '0x7f000001'])('does not create a client wrapper for local or literal host %s', (host) => {
    expect(createDirectConfig('stash', `https://${host}/sub`)).toBeNull();
  });
});
