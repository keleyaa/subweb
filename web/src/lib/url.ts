import { allowedSource, rawAuthority } from './urlPolicy';
import type { ConversionParams, ConversionUrlResult } from '../types';
import { TARGET_OPTIONS, isShareListTarget, ruleSetDisabledReason } from './targets';
export { shortLinkIssue } from './urlPolicy';

const PROXY_SHARE_SCHEME_RE =
  /^(ss|ssr|vmess|vless|trojan|hysteria2|hy2|hysteria|hy|tuic|anytls|wireguard|wg|socks5|socks):\/\/\S+$/iu;

const KNOWN_TARGETS = new Set(TARGET_OPTIONS.map((item) => item.value));

function hasInvalidUrlPathEscape(value: string): boolean {
  return /%(?![\da-f]{2})/iu.test(value.split(/[?#]/u, 1)[0]);
}

function matchesHttpProxyShape(value: string, withAuth: boolean): boolean {
  // Read the explicit port from the authority. URL normalizes default ports.
  const authority = /^https?:\/\/([^/?#]+):([0-9]+)\/?(?=[?#]|$)/iu.exec(value);
  if (!authority || value.includes('\\')) return false;
  try {
    const url = new URL(value);
    const port = Number(authority[2]);
    return Boolean(url.hostname) && url.pathname === '/' && authority[1].includes('@') === withAuth &&
      port > 0 && port <= 65535 && !hasInvalidUrlPathEscape(value);
  } catch {
    return false;
  }
}

function isHttpProxyShare(value: string): boolean {
  return matchesHttpProxyShape(value, true);
}

// A source or rule URL is passed through to the selected backend. Its path
// is checked by allowedSource for the built-in fetcher only.
function hasAllowedHttpOrigin(value: string): boolean {
  if (typeof value !== 'string' || !rawAuthority(value) || /[\\\s\p{C}]/u.test(value)) {
    return false;
  }
  try {
    const url = new URL(value);
    const isLoopbackHttp =
      url.protocol === 'http:' &&
      (url.hostname === '127.0.0.1' || url.hostname === 'localhost');
    return (
      (url.protocol === 'https:' || isLoopbackHttp) &&
      Boolean(url.hostname) &&
      url.port !== '0' &&
      !url.username &&
      !url.password
    );
  } catch {
    return false;
  }
}

export function isValidHttpUrl(value: string): boolean {
  return hasAllowedHttpOrigin(value) && !hasInvalidUrlPathEscape(value);
}

export type ParsedSourcesResult =
  | { ok: true; joined: string; count: number; hasNonHttpsUrl: boolean }
  | { ok: false; error: string };

function splitSources(raw: string): string[] {
  return raw
    .split(/\r\n|\r|\n|\|[^\S\r\n]*(?=(?:https?|ss|ssr|vmess|vless|trojan|hysteria2|hy2|hysteria|hy|tuic|anytls|wireguard|wg|socks5|socks):\/\/)/iu)
    .map((entry) => entry.trim())
    .filter(Boolean);
}

function normalizeSource(value: string): string {
  const entry = value.replaceAll('|', '%7C');
  const fragment = entry.indexOf('#');
  if (fragment < 0) return entry;
  return entry.slice(0, fragment) + entry.slice(fragment).replaceAll(' ', '%20');
}

export function parseSubscriptionSources(raw: string): ParsedSourcesResult {
  if (typeof raw !== 'string') {
    return { ok: false, error: '请先粘贴订阅链接或代理节点 URI。' };
  }
  if (/[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]/u.test(raw)) {
    return { ok: false, error: '输入中包含非法控制字符，请检查粘贴内容。' };
  }

  const segments = splitSources(raw).map(normalizeSource);

  if (segments.length === 0) {
    return { ok: false, error: '请先粘贴订阅链接或代理节点 URI。' };
  }
  if (segments.length > 10) {
    return { ok: false, error: '最多支持 10 条订阅链接或节点 URI。' };
  }

  let hasNonHttpsUrl = false;
  for (const item of segments) {
    if (/[\s\p{C}]/u.test(item)) {
      return { ok: false, error: '订阅地址或节点链接不能包含空白或控制字符。' };
    }
    if (/^https?:\/\//iu.test(item)) {
      if (/^http:\/\//iu.test(item)) hasNonHttpsUrl = true;
      if (isHttpProxyShare(item)) continue;
      if (!hasAllowedHttpOrigin(item)) {
        if (/^http:\/\//iu.test(item) && matchesHttpProxyShape(item, false)) {
          return {
            ok: false,
            error: 'HTTP 代理节点需要认证信息，请填写 http://用户名:密码@主机:端口，可附加 #名称。订阅地址请使用公网 HTTPS。',
          };
        }
        return {
          ok: false,
          error: '订阅链接仅支持公网 HTTPS（本地调试支持 http://127.0.0.1 或 localhost），且不可内嵌账号密码。',
        };
      }
      continue;
    }
    if (!PROXY_SHARE_SCHEME_RE.test(item)) {
      return {
        ok: false,
        error: '仅支持 HTTPS 订阅链接或受支持的现代代理节点 URI（VLESS / Hy2 / AnyTLS / TUIC / VMess / SS / Trojan 等）。',
      };
    }
  }

  return {
    ok: true,
    joined: segments.join('|'),
    count: segments.length,
    hasNonHttpsUrl,
  };
}

export function summarizeSources(raw: string): string {
  const segments = typeof raw === 'string'
    ? splitSources(raw)
    : [];
  if (segments.length === 0) return '支持多条订阅或节点 URI 合并';
  if (segments.length > 1) return `已识别 ${segments.length} 条源`;

  const first = normalizeSource(segments[0]);
  if (isHttpProxyShare(first)) {
    return /^https:\/\//iu.test(first) ? '1 条 HTTPS 代理节点' : '1 条 HTTP 代理节点';
  }
  const shareMatch = PROXY_SHARE_SCHEME_RE.exec(first);
  if (shareMatch) {
    return `1 条 ${shareMatch[1].toLowerCase()} 节点`;
  }
  try {
    const parsed = new URL(first);
    if ((parsed.protocol === 'https:' || parsed.protocol === 'http:') && parsed.host) {
      const parts = parsed.hostname.split('.');
      const shortHost = parsed.hostname.length > 22 && parts.length >= 2
        ? parts.slice(-2).join('.')
        : parsed.hostname;
      return `${shortHost} 的订阅`;
    }
  } catch {
    // Fall back to generic credential-safe summary.
  }
  return '当前输入未完成校验';
}

export function normalizeBackendOrigin(value: string): string | null {
  const trimmed = typeof value === 'string' ? value.trim() : '';
  if (/[?#]/u.test(trimmed) || !rawAuthority(trimmed)) return null;
  // Only custom backend paths allow whitespace. Validate the authority
  // first and keep literal ASCII controls invalid, as in canonicalShortURL.
  if (/[\x00-\x1f\x7f]/u.test(trimmed)) return null;
  const escaped = trimmed.replace(/\p{White_Space}/gu, encodeURIComponent);
  if (!isValidHttpUrl(escaped)) return null;
  return new URL(escaped).href.replace(/\/+$/u, '');
}

export function resolveBackend(params: Pick<ConversionParams, 'apiUrl' | 'defaultApiUrl' | 'customBackendEnabled'>) {
  const defaultApi = normalizeBackendOrigin(params.defaultApiUrl ?? '');
  const cleanApi = params.customBackendEnabled === false && params.defaultApiUrl
    ? defaultApi
    : normalizeBackendOrigin(params.apiUrl);
  return { cleanApi, usesDefaultApi: defaultApi !== null && defaultApi === cleanApi };
}

export function supportsBuiltinInspection(resultUrl: string, defaultApiUrl: string): boolean {
  const builtin = normalizeBackendOrigin(defaultApiUrl);
  if (!builtin) return false;
  try {
    const url = new URL(resultUrl);
    return `${url.origin}${url.pathname}` === `${builtin}/sub`;
  } catch {
    return false;
  }
}

// URL.search is the serialized ASCII query. HTTP(S) additionally escapes
// apostrophes left literal by encodeURIComponent. Do not re-encode '%' or '&'.
export function exceedsQueryLimit(url: URL, limit?: number): boolean {
  return typeof limit === 'number' && Number.isSafeInteger(limit) && limit > 0 &&
    url.search.slice(1).length > limit;
}

export function nodeFilter(raw = ''): string {
  return /[^\s\u0085]/u.test(raw) ? raw : '';
}

export function buildConversionUrl(params: ConversionParams): ConversionUrlResult {
  const sources = parseSubscriptionSources(params.rawUrls);
  if (!sources.ok) {
    return { ok: false, field: 'url', message: sources.error };
  }

  if (params.providerMode) {
    const supported = ['clash', 'stash', 'surge&ver=6'];
    if (!supported.includes(params.target)) {
      return { ok: false, field: 'target', message: '客户端直拉仅支持 Mihomo、Stash 和 Surge 6 的完整配置。' };
    }
    if (params.list) {
      return { ok: false, field: 'provider', message: '客户端直拉需要完整配置，请关闭「仅输出节点列表」或「客户端直连拉取」。' };
    }
    if (!sources.joined.split('|').every((source) => allowedSource(source, true))) {
      return { ok: false, field: 'url', message: '客户端直拉需要 HTTPS 订阅链接。请使用多段域名和有效端口，不能使用 IP 地址、账号密码或 # 标签，地址最多 4096 字节。' };
    }
    if (params.target === 'surge&ver=6' && sources.count !== 1) {
      return { ok: false, field: 'url', message: 'Surge 6 客户端直拉仅支持一条订阅链接。' };
    }
  }

  const { cleanApi, usesDefaultApi } = resolveBackend(params);
  if (!cleanApi) {
    return {
      ok: false,
      field: 'api',
      message: '请填写有效的 HTTPS 转换后端地址，检查路径的百分号编码，并移除查询参数、# 标签和账号密码。',
    };
  }

  const urls = sources.joined.split('|');
  if (!params.providerMode) {
    for (const [index, entry] of urls.entries()) {
      if (!/^https?:\/\//iu.test(entry) || isHttpProxyShare(entry)) continue;
      if (!usesDefaultApi) {
        if (entry.includes('#')) return { ok: false, field: 'url', message: '使用自定义后端时，请移除订阅地址中的 # 及其后的标签。' };
        continue;
      }
      // Subscription labels are local. Do not send them to the API, and
      // keep fragments identifying individual proxy nodes intact.
      const source = entry.split('#', 1)[0];
      urls[index] = source;
      if (!allowedSource(source, false)) {
        return {
          ok: false,
          field: 'url',
          message: '内置后端仅支持公网 HTTPS 订阅和 443 端口。请检查域名或 IP 及路径编码，去掉本地标签后的地址最多 4096 字节。',
        };
      }
    }
  }

  const skipRules = usesDefaultApi && params.list === true && !isShareListTarget(params.target);
  const remoteConfig = skipRules ? '' : (params.remoteConfig ?? '').trim();
  if (!skipRules && params.isManualRemoteConfig && !remoteConfig) {
    return {
      ok: false,
      field: 'config',
      message: '请输入自定义远程规则地址，或切回内置默认规则。',
    };
  }
  if (remoteConfig.includes('#')) {
    return {
      ok: false,
      field: 'config',
      message: '远程分流规则地址必须是有效的 HTTPS URL，不能包含片段。',
    };
  }
  if (remoteConfig && !hasAllowedHttpOrigin(remoteConfig)) {
    return { ok: false, field: 'config', message: '请填写有效的 HTTPS 远程分流规则地址。' };
  }
  if (usesDefaultApi && remoteConfig && !allowedSource(remoteConfig, false)) {
    return {
      ok: false,
      field: 'config',
      message: '远程规则需要公网 HTTPS 地址和 443 端口。请检查域名或 IP 及路径编码，地址最多 4096 字节。',
    };
  }

  const include = nodeFilter(params.include);
  const exclude = nodeFilter(params.exclude);
  for (const [field, filter] of [['include', include], ['exclude', exclude]] as const) {
    const label = field === 'include' ? '包含节点' : '排除节点';
    if (new TextEncoder().encode(filter).length > 4096) {
      return { ok: false, field, message: `${label}的正则表达式不可超过 4096 字节。` };
    }
    if (/\p{C}/u.test(filter)) {
      return { ok: false, field, message: `${label}的正则表达式不可包含控制字符。` };
    }
  }

  const targetValue = KNOWN_TARGETS.has(params.target) ? params.target : encodeURIComponent(params.target || 'clash');
  const query: string[] = [`target=${targetValue}`, `url=${encodeURIComponent(urls.join('|'))}`];

  if (remoteConfig) query.push(`config=${encodeURIComponent(remoteConfig)}`);
  if (include) query.push(`include=${encodeURIComponent(include)}`);
  if (exclude) query.push(`exclude=${encodeURIComponent(exclude)}`);
  if (params.emoji === false) query.push('emoji=false');
  if (typeof params.udp === 'boolean') query.push(`udp=${params.udp ? 'true' : 'false'}`);
  if (typeof params.scv === 'boolean') query.push(`scv=${params.scv ? 'true' : 'false'}`);
  if (params.sort === true) query.push('sort=true');
  if (params.list === true) query.push('list=true');
  if (params.preserve === false) query.push('preserve=0');
  if (params.strict === true) query.push('strict=1');
  if (params.providerMode === true) query.push('mode=provider');
  if (params.ruleSet && !ruleSetDisabledReason(params.target, !!params.list, remoteConfig)) {
    query.push('rule_set=1');
  }

  const url = new URL(`${cleanApi}/sub?${query.join('&')}`);
  const maxRequestBytes = params.conversionMaxRequestBytes;
  if (usesDefaultApi && exceedsQueryLimit(url, maxRequestBytes)) {
    return {
      ok: false,
      field: 'url',
      message: `转换参数编码后超过内置后端的 ${maxRequestBytes} 字节限制，请减少订阅地址或筛选内容。`,
    };
  }

  return {
    ok: true,
    api: cleanApi,
    url: url.href,
  };
}

export function maskSensitiveUrl(url: string): string {
  if (!url) return '';
  return url
    .replace(/([?&](?:url|config|token|access_token|key|passwd|password|auth)=)[^&#]+/giu, '$1••••')
    .replace(/(\/managed\/)[a-f0-9]{16,}/giu, '$1••••');
}
