// URL normalizes an empty port, empty userinfo, encoded host names and
// shorthand IPv4 before callers can inspect them. Check the input as well.
export function rawAuthority(value: string): string | null {
  const authority = /^https?:\/\/([^/?#]+)/iu.exec(value)?.[1];
  if (!authority || /[@%\\\s\p{C}]/u.test(authority) || authority.endsWith(':')) return null;
  return authority;
}

function validHostname(host: string): boolean {
  if (host.length > 253 || !/^[a-zA-Z0-9.-]+$/u.test(host)) return false;
  const labels = host.split('.');
  return labels.length >= 2 && !/^\d+$/u.test(labels.at(-1)!) &&
    labels.every(label => label.length >= 1 && label.length <= 63 && !label.startsWith('-') && !label.endsWith('-'));
}

// Mirrors internal/netguard/address.go. Inspect the URL parser's canonical
// literal only. Domain names are still resolved and checked by the server.
const nonPublicV4 = [
  '0.0.0.0/8', '10.0.0.0/8', '100.64.0.0/10', '127.0.0.0/8',
  '168.63.129.16/32', // Microsoft Azure platform virtual IP (WireServer/DNS)
  '169.254.0.0/16', '172.16.0.0/12', '192.0.0.0/24', '192.0.2.0/24',
  '192.88.99.0/24', '192.168.0.0/16', '198.18.0.0/15', '198.51.100.0/24',
  '203.0.113.0/24', '224.0.0.0/4', '240.0.0.0/4',
].map(entry => {
  const [host, bits] = entry.split('/');
  const shift = 32 - Number(bits);
  return { shift, prefix: ipv4Number(host) >>> shift };
});

function ipv4Number(host: string): number {
  return host.split('.').reduce((value, octet) => value * 256 + Number(octet), 0);
}

function publicIPv6(host: string): boolean {
  // URL.hostname returns a bracketed and compressed canonical IPv6 literal.
  const [left, right] = host.slice(1, -1).split('::');
  const start = left ? left.split(':') : [];
  const end = right ? right.split(':') : [];
  const parts = [...start, ...Array(8 - start.length - end.length).fill('0'), ...end];
  const [a, b, c] = parts.map(part => Number.parseInt(part, 16));
  return a >= 0x2000 && a < 0x4000 &&
    !(a === 0x2001 && (b < 0x0200 || b === 0x0db8)) && a !== 0x2002 &&
    !(a === 0x2620 && b === 0x004f && c === 0x8000) && !(a === 0x3fff && b < 0x1000);
}

export function allowedSource(value: string, provider: boolean): boolean {
  const authority = rawAuthority(value);
  if (!authority || value.includes('\\') || value.includes('#') || /[\s\p{C}]/u.test(value) ||
      new TextEncoder().encode(value).length > 4096 || /%(?![\da-f]{2})/iu.test(value.split('?', 1)[0])) return false;
  try {
    const url = new URL(value);
    if (url.protocol !== 'https:' || url.port === '0' || (!provider && url.port && url.port !== '443')) return false;
    const host = url.hostname;
    const original = authority.replace(/:\d+$/u, '');
    if (host.startsWith('[')) return !provider && publicIPv6(host);
    if (host !== original.toLowerCase()) return false;
    if (/^\d+\.\d+\.\d+\.\d+$/u.test(host)) {
      const address = ipv4Number(host);
      return !provider && !nonPublicV4.some(({ prefix, shift }) => (address >>> shift) === prefix);
    }
    return validHostname(original);
  } catch {
    return false;
  }
}

// Go retains an already valid RawPath. Otherwise it escapes the whole
// decoded path, including e.g. vertical bars. The original authority (even
// an explicit default port) contributes to the stored byte count.
function shortURLBytes(value: string, authorityEnd: number, rawPath: string, pathBytes: string): number {
  const encoder = new TextEncoder();
  let length = authorityEnd;
  if (/^[a-zA-Z0-9._~!$&'()*+,;=:@%/\[\]-]*$/u.test(rawPath)) {
    length += rawPath.length;
  } else {
    for (const byte of pathBytes) {
      length += /[a-zA-Z0-9._~$&+,;=:@/-]/u.test(byte) ? 1 : 3;
    }
  }
  const query = value.slice(authorityEnd + rawPath.length);
  for (const byte of encoder.encode(query)) {
    length += byte <= 32 || byte >= 127 || '"#<>\''.includes(String.fromCharCode(byte)) ? 3 : 1;
  }
  return length;
}

// Mirror canonicalShortURL + validTargetURL before loading Turnstile or
// submitting a creation request. Local development may use the built-in HTTP API.
export function shortLinkIssue(value: string, apiUrl: string, customEnabled = true): string {
  if (!value) return '';
  const invalid = '短链需要有效的转换地址，不能包含账号密码、片段或无效端口。';
  const dirtyPath = '转换地址的路径须以 /sub 结尾，且不能包含重复斜杠或相对路径。';
  const authority = rawAuthority(value);
  if (!authority || value.includes('#')) return invalid;
  const authorityEnd = value.indexOf('://') + 3 + authority.length;
  const rawPath = value.slice(authorityEnd).split('?', 1)[0];
  // Go escapes Unicode whitespace in paths. Keep the raw spelling for its
  // whole-path re-escaping and the stored byte limit.
  if (/[\\\x00-\x1f\x7f]/u.test(rawPath)) return '转换地址路径不能包含反斜杠或控制字符。';
  const query = value.slice(authorityEnd + rawPath.length);
  if (/[\\\s\p{C}]/u.test(query)) return invalid;
  try {
    const url = new URL(value);
    if (url.port === '0' || url.username || url.password) return invalid;
    if (/%(?![\da-f]{2})/iu.test(rawPath)) return '转换地址路径包含无效的百分号编码。';
    // Go unescapes path bytes without requiring UTF-8. Keep one code unit
    // per byte so encoded slashes and dots still participate in path checks.
    const pathBytes = rawPath.replace(/\P{ASCII}+/gu, encodeURIComponent)
      .replace(/%([\da-f]{2})/giu, (_, hex: string) => String.fromCharCode(Number.parseInt(hex, 16)));
    if (shortURLBytes(value, authorityEnd, rawPath, pathBytes) > 8192) {
      return '转换链接超过 8192 字节，无法生成短链。请减少订阅地址或筛选内容后重新生成。';
    }
    if (!pathBytes.endsWith('/sub') || pathBytes.split('/').slice(1).some(part => !part || part === '.' || part === '..')) return dirtyPath;
    if (apiUrl && pathBytes === '/sub' && url.origin === new URL(apiUrl).origin) {
      // Go's url.ParseQuery rejects unescaped semicolons and malformed escapes.
      if (/%(?![\da-f]{2})/iu.test(query)) return '转换地址查询串包含无效的百分号编码。';
      if (query.includes(';')) return '转换地址查询串中的分号需要编码为 %3B。';
      return '';
    }
    if (!customEnabled) return '当前服务仅支持为内置后端生成短链。';
    if (url.protocol !== 'https:') return '自定义后端生成短链需要 HTTPS，请更换后端地址后重新生成链接。';
    const hostname = authority.replace(/:\d+$/u, '');
    if (!validHostname(hostname) || url.hostname !== hostname.toLowerCase()) return '自定义后端生成短链需要有效的多段域名，不能使用 IP 地址。';
    return '';
  } catch {
    return invalid;
  }
}
