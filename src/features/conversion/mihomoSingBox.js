import { domainName } from '../url/httpUrl.js';

const isMap = (value) => value !== null && typeof value === 'object' && !Array.isArray(value);
const only = (value, keys) => isMap(value) && Object.keys(value).every((key) => keys.includes(key));
const port = (value) => Number.isInteger(value) && value >= 1 && value <= 65535;
const ipv4 = (value) => typeof value === 'string' && /^(?:0|[1-9]\d{0,2})(?:\.(?:0|[1-9]\d{0,2})){3}$/u.test(value) && value.split('.').every((part) => Number(part) <= 255);
const single = (value) => Array.isArray(value) && value.length === 1 ? value[0] : null;

function makeDNS(dns) {
  if (!only(dns, ['enable', 'ipv6', 'enhanced-mode', 'use-hosts', 'use-system-hosts', 'default-nameserver', 'nameserver', 'nameserver-policy']) ||
      dns.enable !== true || ![false, undefined].includes(dns.ipv6) || !['redir-host', undefined].includes(dns['enhanced-mode']) ||
      ![false, undefined].includes(dns['use-hosts']) || dns['use-system-hosts'] !== false) throw new Error('dns');
  const bootstrap = single(dns['default-nameserver']);
  if (bootstrap !== null && !ipv4(bootstrap)) throw new Error('dns');
  const servers = bootstrap ? [{ type: 'udp', tag: 'bootstrap', server: bootstrap }] : [];
  const tags = new Map();
  function addDoH(value) {
    const match = typeof value === 'string' && /^https:\/\/([a-zA-Z0-9.-]+)(?::([1-9]\d{0,4}))?(\/(?:[a-zA-Z0-9_-]+\/)*[a-zA-Z0-9_-]*)$/u.exec(value);
    if (!match) throw new Error('dns');
    const [, server, rawPort, path] = match;
    const serverPort = rawPort ? Number(rawPort) : 443;
    const literal = ipv4(server);
    if (!port(serverPort) || (!literal && !(bootstrap && domainName(server)))) throw new Error('dns');
    if (!tags.has(value)) {
      const tag = `dns-${tags.size + 1}`;
      tags.set(value, tag);
      servers.push({ type: 'https', tag, server, server_port: serverPort, path, ...(!literal && { domain_resolver: 'bootstrap' }) });
    }
    return tags.get(value);
  }
  const final = addDoH(single(dns.nameserver));
  if (Object.hasOwn(dns, 'default-nameserver') && !bootstrap) throw new Error('dns');
  const policy = Object.hasOwn(dns, 'nameserver-policy') ? dns['nameserver-policy'] : {};
  if (!isMap(policy) || Object.keys(policy).length > 256) throw new Error('dns');
  const policies = Object.entries(policy).map(([key, value]) => ({
    suffix: key.startsWith('+.'), name: domainName(key.startsWith('+.') ? key.slice(2) : key), server: addDoH(single(value) ?? value),
  }));
  const matches = ({ name, suffix }, host) => name === host || (suffix && host.endsWith(`.${name}`));
  if (policies.some((entry, index) => !entry.name || policies.slice(0, index).some((previous) => matches(previous, entry.name) || matches(entry, previous.name)))) throw new Error('dns');
  const rules = policies.flatMap(({ name, suffix, server }) => [
    { domain: [name], action: 'route', server },
    ...(suffix ? [{ domain_suffix: [`.${name}`], action: 'route', server }] : []),
  ]);
  return {
    config: { servers, final, strategy: 'ipv4_only', ...(rules.length && { rules }) },
    forDomain: (host) => policies.find((entry) => matches(entry, host))?.server ?? final,
  };
}

function echOptions(value, forDomain) {
  if (!only(value, ['enable', 'config', 'query-server-name']) || typeof value.enable !== 'boolean') throw new Error('ech');
  const config = value.config;
  const query = value['query-server-name'];
  if (!value.enable) {
    if (Object.keys(value).length > 1) throw new Error('ech');
    return { ech: { enabled: false } };
  }
  if (config !== undefined) {
    if (query !== undefined || typeof config !== 'string' || !/^[A-Za-z0-9+/]+={0,2}$/u.test(config) || config.length % 4 !== 0) throw new Error('ech');
    const wire = atob(config);
    const u16 = (offset) => wire.charCodeAt(offset) * 256 + wire.charCodeAt(offset + 1);
    if (wire.length < 7 || u16(0) !== wire.length - 2) throw new Error('ech');
    for (let offset = 2; offset < wire.length;) {
      const size = u16(offset + 2);
      if (!size || offset + 4 + size > wire.length) throw new Error('ech');
      offset += 4 + size;
    }
    return { ech: { enabled: true, config: ['-----BEGIN ECH CONFIGS-----', ...config.match(/.{1,64}/gu), '-----END ECH CONFIGS-----'] } };
  }
  const host = domainName(query);
  if (!host) throw new Error('ech');
  return { ech: { enabled: true, query_server_name: host }, domain_resolver: forDomain(host) };
}

function makeOutbounds(proxies, forDomain) {
  if (!Array.isArray(proxies) || !proxies.length) throw new Error('node');
  const tags = new Set(['DIRECT']);
  return proxies.map((node) => {
    if (!only(node, ['name', 'type', 'server', 'port', 'uuid', 'tls', 'servername', 'udp', 'network', 'ech-opts']) ||
        typeof node.name !== 'string' || !node.name || node.name.trim() !== node.name || /[,\p{C}]/u.test(node.name) ||
        /^(DIRECT|REJECT|REJECT-DROP|PASS|GLOBAL|COMPATIBLE)$/iu.test(node.name) || tags.has(node.name) ||
        node.type !== 'vless' || !ipv4(node.server) || !port(node.port) || !domainName(node.servername) ||
        node.tls !== true || !['tcp', undefined].includes(node.network) || ![false, undefined].includes(node.udp) ||
        typeof node.uuid !== 'string' || !/^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/iu.test(node.uuid)) throw new Error('node');
    tags.add(node.name);
    const { ech, domain_resolver } = Object.hasOwn(node, 'ech-opts') ? echOptions(node['ech-opts'], forDomain) : {};
    return {
      tag: node.name, type: 'vless', server: node.server, server_port: node.port, uuid: node.uuid, network: 'tcp',
      ...(domain_resolver && { domain_resolver }),
      tls: { enabled: true, server_name: node.servername, ...(ech && { ech }) },
    };
  });
}

function makeRoute(source, outbounds) {
  const tags = new Set(outbounds.map(({ tag }) => tag));
  const rules = [];
  let final;
  for (const [index, rule] of source.entries()) {
    const [kind, ...parts] = rule.split(',').map((part) => part.trim());
    const target = parts.at(-1);
    if (!tags.has(target)) throw new Error('rules');
    if (kind === 'MATCH' && parts.length === 1 && index === source.length - 1) {
      final = target;
    } else if ((kind === 'DOMAIN' || kind === 'DOMAIN-SUFFIX') && parts.length === 2 && domainName(parts[0])) {
      const host = domainName(parts[0]);
      const match = kind === 'DOMAIN' ? { domain: [host] } : { domain: [host], domain_suffix: [`.${host}`] };
      if (target === 'DIRECT') rules.push({ ...match, action: 'resolve' });
      rules.push({ ...match, action: 'route', outbound: target });
    } else {
      throw new Error('rules');
    }
  }
  if (!final) throw new Error('rules');
  if (final === 'DIRECT') rules.push({ action: 'resolve' });
  return { final, rules };
}

export function toSingBox(config) {
  if (!only(config, ['mixed-port', 'mode', 'allow-lan', 'dns', 'proxies', 'rules']) ||
      !port(config['mixed-port']) || config['mixed-port'] < 1024 || ![false, undefined].includes(config['allow-lan'])) throw new Error('profile');
  const { config: dns, forDomain } = makeDNS(config.dns);
  const outbounds = [...makeOutbounds(config.proxies, forDomain), { type: 'direct', tag: 'DIRECT' }];
  return {
    dns,
    inbounds: [{ type: 'mixed', tag: 'local-mixed', listen: '127.0.0.1', listen_port: config['mixed-port'] }],
    outbounds,
    // 仅为拨号器提供默认引导；显式 ECH 解析器和 resolve 动作仍按各自的 DNS 策略工作。
    route: { ...makeRoute(config.rules, outbounds), default_domain_resolver: dns.final },
  };
}
