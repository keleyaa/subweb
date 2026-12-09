import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { exportMihomoOverlay, exportSingBox } from '../../../src/features/conversion/localMihomo';

const source = readFileSync(new URL('../../fixtures/mihomo-local-preserve.yaml', import.meta.url), 'utf8');
const localConfigVue = readFileSync(new URL('../../../src/features/conversion/LocalConfig.vue', import.meta.url), 'utf8');

describe('local Mihomo file export', () => {
  it('strips a leading UTF-8 BOM in LocalConfig.vue and exportMihomoOverlay', () => {
    expect(localConfigVue).toContain("new TextDecoder('utf-8', { fatal: true }).decode(buffer)");
    expect(localConfigVue).not.toContain('ignoreBOM: true');

    const bomOutput = exportMihomoOverlay(`\uFEFF${source}`, 'demo.example.test');
    expect(bomOutput.content.startsWith('\uFEFF')).toBe(false);
    expect(bomOutput.content.replace('  - "DOMAIN,demo.example.test,DIRECT"\n', '')).toBe(source);

    const firstLineRules = '\uFEFFrules:\n  - MATCH,DIRECT\nproxies:\n  - { name: n1 }\n';
    const firstLineOutput = exportMihomoOverlay(firstLineRules, 'demo.example.test');
    expect(firstLineOutput.content).toBe(
      'rules:\n  - "DOMAIN,demo.example.test,DIRECT"\n  - MATCH,DIRECT\nproxies:\n  - { name: n1 }\n',
    );
  });

  it('inserts the rule without rewriting DNS, ECH, comments or line endings', () => {
    const crlf = source.replaceAll('\n', '\r\n');
    const output = exportMihomoOverlay(crlf, 'Demo.Example.test');
    expect(output.filename).toBe('subweb-mihomo-overlay.yaml');
    expect(output.content.replace('  - "DOMAIN,demo.example.test,DIRECT"\r\n', '')).toBe(crlf);
    expect(exportMihomoOverlay(output.content, 'demo.example.test').content).toBe(output.content);
  });

  it('handles a flow-style rules list and does not edit a block it cannot identify', () => {
    const flow = 'proxies: [{name: fixture}]\nrules: ["MATCH,DIRECT"]\n';
    expect(exportMihomoOverlay(flow, 'a.example.test').content).toContain('rules: ["DOMAIN,a.example.test,DIRECT", "MATCH,DIRECT"]');
    expect(() => exportMihomoOverlay('proxies: [{name: fixture}]\nrules:\n  - >-\n    MATCH,DIRECT\n', 'a.example.test')).toThrow('yaml');
  });

  it.each([
    [`${source}rules: ["MATCH,DIRECT"]`, 'yaml'],
    [`${source}---\nrules: []`, 'yaml'],
    [source.replace('rules:', 'rules: &rules'), 'yaml'],
    ['proxies: []', 'profile'],
    ['a'.repeat(512 * 1024 + 1), 'size'],
  ])('rejects ambiguous or unbounded files (%#)', (input, code) => {
    expect(() => exportMihomoOverlay(input, 'a.example.test')).toThrow(code);
  });

  it('rejects a rule that is not an exact DNS domain', () => {
    expect(() => exportMihomoOverlay(source, 'example.test,PROXY')).toThrow('domain');
  });
});

describe('local Mihomo to sing-box conversion', () => {
  it('strips a leading UTF-8 BOM before converting to sing-box JSON', () => {
    const file = exportSingBox(`\uFEFF${source}`);
    const config = JSON.parse(file.content);
    expect(file.filename).toBe('subweb-sing-box.json');
    expect(config.outbounds[0].tag).toBe('fixture');
  });

  it('maps default and split DNS, bootstrap, and the ECH query to the matching DNS server', () => {
    const file = exportSingBox(source);
    const config = JSON.parse(file.content);
    expect(file.filename).toBe('subweb-sing-box.json');
    expect(config.dns.final).toBe('dns-1');
    expect(config.dns.servers).toEqual([
      { type: 'udp', tag: 'bootstrap', server: '192.0.2.53' },
      { type: 'https', tag: 'dns-1', server: 'dns.example.test', server_port: 443, path: '/dns-query', domain_resolver: 'bootstrap' },
      { type: 'https', tag: 'dns-2', server: 'private-dns.example.test', server_port: 443, path: '/query', domain_resolver: 'bootstrap' },
    ]);
    expect(config.dns.rules).toEqual([
      { domain: ['private.example.test'], action: 'route', server: 'dns-2' },
      { domain_suffix: ['.private.example.test'], action: 'route', server: 'dns-2' },
    ]);
    expect(config.outbounds[0]).toMatchObject({
      type: 'vless', tag: 'fixture', server: '192.0.2.20', server_port: 443, network: 'tcp', domain_resolver: 'dns-2',
      tls: { enabled: true, server_name: 'origin.example.test', ech: { enabled: true, query_server_name: 'ech.private.example.test' } },
    });
    expect(config.route).toEqual({
      final: 'fixture', default_domain_resolver: 'dns-1', rules: [
        { domain: ['files.private.example.test'], action: 'resolve' },
        { domain: ['files.private.example.test'], action: 'route', outbound: 'DIRECT' },
      ],
    });
    expect(config.inbounds[0]).toMatchObject({ type: 'mixed', listen: '127.0.0.1', listen_port: 17890 });
  });

  it('wraps the same inline ECH bytes without replacing them with a DNS lookup', () => {
    const file = exportSingBox(source.replace('query-server-name: ech.private.example.test', 'config: AAUAAQABAQ=='));
    const [header, data, footer] = JSON.parse(file.content).outbounds[0].tls.ech.config;
    expect([header, data, footer]).toEqual(['-----BEGIN ECH CONFIGS-----', 'AAUAAQABAQ==', '-----END ECH CONFIGS-----']);
  });

  it.each([
    ['  ipv6: false', '  enhanced-mode: fake-ip', 'dns'],
    ['  use-system-hosts: false\n', '', 'dns'],
    ['  nameserver: [', '  fallback: [192.0.2.53]\n  nameserver: [', 'dns'],
    ['    \'+.private.example.test\':', '    \'*.private.example.test\':', 'dns'],
    ['  nameserver-policy:', '  nameserver-policy:\n    x.private.example.test: https://dns.example.test/dns-query', 'dns'],
    ['    server: 192.0.2.20', '    server: node.example.test', 'node'],
    ['    tls: true', '    tls: true\n    network: ws', 'node'],
    ['    tls: true', '    tls: true\n    reality-opts: {}', 'node'],
    ['      query-server-name: ech.private.example.test', '      query-server-name: ""', 'ech'],
    ['      query-server-name: ech.private.example.test', '      config: not-base64', 'ech'],
    ['  - MATCH,fixture', '  - GEOIP,cn,DIRECT\n  - MATCH,fixture', 'rules'],
    ['  - MATCH,fixture', '  - MATCH,missing', 'rules'],
    ['mode: rule', 'mode: rule\nproxy-groups: []', 'profile'],
  ])('rejects unsupported input instead of generating a different policy (%#)', (before, after, code) => {
    expect(() => exportSingBox(source.replace(before, after))).toThrow(code);
  });
});
