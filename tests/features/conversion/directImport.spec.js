import { parse } from 'yaml';
import { describe, expect, it } from 'vitest';
import { createDirectConfig, getDirectTarget } from '../../../src/features/conversion/directImport';

const source = 'https://source.example.test/sub?z=a%2Fb&token=synthetic%2Cvalue&z=2';

describe('client direct config', () => {
  it('keeps the original URL path and query in the generated file', () => {
    expect(createDirectConfig('stash', ` \n ${source}\r\n `)?.content).toContain(`url: "${source}"`);
  });

  it.each([
    '', 'https://first.example.test\nhttps://second.example.test', `${source}|${source}`,
    'ss://synthetic@host.example.test', 'http://localhost/test', 'https:source.example.test',
    'https://user:pass@source.example.test/', 'https://source.example.test/#token',
    'https://source.example.test/a b', 'https://source.example.test/a\tb',
    'https://source.example.test/a\\path', 'https://source.example.test/a%0aRule',
    'https://source.example.test/%oops',
  ])('rejects ambiguous, multiple, or unsafe input: %s', (input) => {
    expect(createDirectConfig('stash', input)).toBeNull();
  });

  it.each(['shadowrocket', 'singbox', 'v2rayn', 'mixed', 'surge&ver=4', '__proto__'])('provides no wrapper for %s', (target) => {
    expect(getDirectTarget(target)).toBeNull();
    expect(createDirectConfig(target, source)).toBeNull();
  });

  it.each([
    ['clash', 'subweb-mihomo.yaml', 'proxy-providers:', 'use: [Subweb-Source]', 'MATCH,Subweb'],
    ['stash', 'subweb-stash.yaml', 'proxy-providers:', 'use: [Subweb-Source]', 'MATCH,漏网之鱼'],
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

  it('keeps Stash routing independent of the device-fetched nodes', () => {
    const d = parse(createDirectConfig('stash', source).content);
    expect(d['proxy-providers']['Subweb-Source'].url).toBe(source);
    expect(d.proxies).toBeUndefined();
    expect(d.dns).toBeUndefined();
    const groups = new Map(d['proxy-groups'].map(g => [g.name, g]));
    expect(groups.get('手动切换').use).toEqual(['Subweb-Source']);
    expect(groups.get('香港节点')).toMatchObject({ use: ['Subweb-Source'], proxies: ['手动切换'], filter: expect.stringContaining('香港') });
    const usFilter = groups.get('美国节点').filter;
    expect(usFilter).toMatch(/^\(\?i\)/);
    const us = new RegExp(usFilter.slice(4), 'i');
    for (const name of ['US-Los Angeles', '线路_us01', 'USA', '美国01']) expect(us.test(name)).toBe(true);
    for (const name of ['Australia-Sydney', 'Russia-Moscow', 'Frankfurt']) expect(us.test(name)).toBe(false);
    expect(groups.has('其他节点')).toBe(false);
    expect(groups.get('全部节点')).toEqual({ name: '全部节点', type: 'select', use: ['Subweb-Source'] });
    expect(d.rules[0]).toBe('DOMAIN-SUFFIX,doubleclick.net,REJECT');
    expect(d.rules).toContain('DOMAIN-SUFFIX,telegram.org,电报消息');
    for (const cidr of ['127.0.0.0/8', '10.0.0.0/8', '172.16.0.0/12', '192.168.0.0/16']) {
      expect(d.rules).toContain(`IP-CIDR,${cidr},国内直连,no-resolve`);
    }
    expect(d.rules.at(-1)).toBe('MATCH,漏网之鱼');
    const valid = new Set(['DIRECT', 'REJECT', ...groups.keys()]);
    for (const rule of d.rules) {
      const parts = rule.split(',');
      const policy = parts.at(-1) === 'no-resolve' ? parts.at(-2) : parts.at(-1);
      expect(valid.has(policy)).toBe(true);
    }
    for (const group of groups.values()) {
      expect(group.use?.length || group.proxies?.length).toBeTruthy();
      for (const member of group.proxies ?? []) expect(valid.has(member)).toBe(true);
    }
  });

  it('lets clients derive the provider cache path from each original URL', () => {
    for (const target of ['clash', 'stash']) expect(createDirectConfig(target, source)?.content).not.toMatch(/^\s*path:/mu);
  });

  it('rejects literal delimiters in line-based files without rewriting the original', () => {
    const url = 'https://source.example.test/sub?token=a,b;z';
    expect(createDirectConfig('stash', url)?.content).toContain(`url: "${url}"`);
    for (const target of ['loon', 'quanx', 'surge&ver=6', 'surfboard']) expect(createDirectConfig(target, url)).toBeNull();
  });

  it.each(['127.0.0.1', '[::1]', 'localhost', 'printer.local', 'home.arpa', 'printer.home.arpa', `edge.${'a'.repeat(64)}`, '0x7f000001'])('does not create a client wrapper for local or literal host %s', (host) => {
    expect(createDirectConfig('stash', `https://${host}/sub`)).toBeNull();
  });
});
