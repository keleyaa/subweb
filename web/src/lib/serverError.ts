import { dnsIncompatibilityHint, type DNSHintContext } from './diagnostics';
import { retryMessage } from './retryAfter';

export { retryMessage };

const messages = new Map<string, string>([
  ['invalid_url', '链接无效，请检查订阅地址和转换后端。'],
  ['missing_url', '请填写订阅地址或节点链接。'],
  ['invalid_target', '目标客户端无效，请重新选择。'],
  ['invalid_query', '转换参数无效，请检查目标客户端和订阅地址。'],
  ['invalid_body', '请求内容格式错误，请检查输入。'],
  ['bad_path', '请求路径无效，请检查后端地址。'],
  ['misdirected_request', '访问域名与服务配置不匹配。'],
  ['unsupported_media_type', '请求格式不受支持，请检查后端版本。'],
  ['method_not_allowed', '请求方式不受支持，请检查后端版本。'],
  ['rate_limited', '请求过于频繁。'],
  ['too_many_inflight', '并发请求过多。'],
  ['busy', '服务繁忙。'],
  ['not_ready', '服务尚未就绪。'],
  ['internal_error', '服务内部出错。'],
  ['client_closed', '请求已取消。'],
  ['timeout', '请求超时。'],
  ['store_unavailable', '存储服务暂不可用。'],
  ['short_capacity', '短链数量已达上限，已有短链仍可使用。'],
  ['turnstile_failed', '人机验证失败，请重新验证。'],
  ['turnstile_timeout', '人机验证超时，请重新验证。'],
  ['request_too_large', '请求过大，请减少订阅地址或筛选内容。'],
  ['response_too_large', '上游响应过大，请缩减订阅或规则文件。'],
  ['origin_not_allowed', '本站不允许从当前页面发起请求，请检查访问域名。'],
  ['url_not_allowed', '来源地址不允许访问，请使用公网 HTTPS 订阅和规则地址。'],
  ['invalid_regex', '筛选正则表达式无效或过长，请检查包含和排除条件。'],
  ['regex_timeout', '正则匹配超时，请简化筛选表达式。'],
  ['no_nodes', '没有可用节点，请检查订阅、筛选条件和目标客户端。'],
  ['too_many_nodes', '节点数量超过上限，请减少订阅来源。'],
  ['alias_unavailable', '短链别名已被占用，请更换别名。'],
  ['invalid_alias', '短链别名无效，请检查格式或更换别名。'],
  ['not_found', '未找到请求的资源，请检查链接是否有效。'],
  ['provider_unsupported', '当前目标或选项不支持客户端直拉，请检查配置。'],
  ['text_field_invalid', '目标格式无法表示节点字段，请查看诊断中的过滤原因。'],
  ['node_incompatible', '目标客户端无法完整保留节点设置，请检查兼容性。'],
  ['rule_incompatible', '目标客户端无法完整保留分流规则，请检查规则和策略。'],
  ['config_invalid', '分流配置无效，请检查配置内容和策略组。'],
  ['upstream_http_error', '上游服务返回错误，请检查订阅和规则地址是否有效。'],
  ['upstream_error', '无法读取上游订阅或规则，请检查来源服务。'],
  ['upstream_timeout', '上游订阅或规则请求超时。'],
  ['upstream_redirect_blocked', '上游重定向未获允许，请改用最终的公网 HTTPS 地址。'],
  ['dns_non_public', '来源域名没有可访问的公网地址，请检查来源域名和 DNS 设置。'],
  ['dns_lookup_failed', '无法解析来源域名，请检查域名和 DNS 设置。'],
  ['dns_timeout', '来源域名解析超时。'],
  ['parse_failed', '无法解析订阅内容，请检查来源格式。'],
  ['render_failed', '无法生成目标配置，请检查节点和分流规则。'],
  ['unauthorized', '管理令牌无效，请检查令牌。'],
  ['quota_exceeded', '本站已达到 256 条有效托管订阅的上限。'],
  ['strict_not_supported_for_managed', '托管订阅暂不支持严格模式，请关闭严格保留 DNS 分流后重新生成链接。'],
]);

type ErrorContext = DNSHintContext | 'hosted' | 'hosted-owner';
const detailCodes = new Set(['node_incompatible', 'rule_incompatible', 'config_invalid', 'no_nodes', 'text_field_invalid']);

function safeDetail(code: string, value: unknown): string {
  if (typeof value !== 'string' || /[<>\p{Cc}\p{Cf}]|:\/\//u.test(value)) return '';
  let check = value.trim();
  // Mask known field-only phrases for the sensitive-value check. Never
  // exempt a whole message just because it contains a recognized phrase.
  if (code === 'node_incompatible' || code === 'no_nodes') {
    check = check
      .replace(/Hysteria2 需要有效的 obfs\.type 和 obfs\.password(?=$|[，。]|\)$|\) \(没有可用成员的策略组 )/gu, '')
      .replace(/不支持使用 token 的 TUIC v4 节点(?=$|[，。])/gu, '')
      .replace(/Mihomo 节点的 (?:obfs-)?password 类型或值无效，已跳过该节点/gu, '');
  }
  if (/(?:token|secret|password|authorization|bearer|api[_-]?key)\b/iu.test(check)) return '';
  if (code === 'config_invalid' || code === 'no_nodes' || code === 'text_field_invalid') {
    // The engine quotes up to eight group names. A long literal group
    // name is valid only in this position, never as an unlabelled value.
    check = check.replace(/策略组 "(?:[^"\\]|\\.){1,96}"(?:、"(?:[^"\\]|\\.){1,96}"){0,7}/gu, '');
  }
  if (/[a-z0-9_-]{48,}/iu.test(check)) return '';
  // Remove the English prefix before clipping so long group summaries
  // still match the closing parenthesis.
  const summary = code === 'no_nodes' || code === 'text_field_invalid'
    ? /\((没有可用成员的策略组 .*)\)$/u.exec(value.trim())
    : null;
  const detail = summary?.[1] ?? value.trim();
  if (detail.length <= 512) return detail;
  if (!detailCodes.has(code) && code !== 'dns_incompatible') return '';
  // Inspect the entire message before clipping it. Preserve surrogate pairs.
  return detail.slice(0, 511).replace(/[\uD800-\uDBFF]$/u, '') + '…';
}

function localizedReason(code: string, detail: string, context: ErrorContext): string | undefined {
  if (code === 'not_found' && context === 'hosted-owner') return '未找到该托管订阅或令牌无效。';
  if (code === 'not_found' && context === 'hosted') return '未找到托管服务，请检查是否已启用托管订阅。';
  if (code === 'config_invalid') {
    if (detail.startsWith('DNS ') && detail.includes('超过上限')) return detail + '。请减少来源中的 DNS 条目或缩小解析器池。';
    if (/^(?:单个远程规则集|远程规则集|Clash payload)/u.test(detail) && detail.includes('上限')) {
      return detail + '。请减少远程规则集的数量或内容。';
    }
    if (detail.includes('no custom_proxy_group')) return '分流配置缺少自定义策略组，请补充策略组或更换规则。';
    if (detail.includes('regex budget')) return '分流配置的正则匹配超过限制，请减少或简化策略组选择器。';
  }
  if (code === 'rate_limited') {
    if (detail === 'daily limit reached') return '当前周期的短链创建额度已用完。';
    if (detail === 'too many verification attempts') return '验证请求过于频繁。';
  }
  const reason = messages.get(code);
  if (!reason || !detailCodes.has(code)) return reason;
  return /\p{Script=Han}/u.test(detail) ? reason + ' ' + detail : reason;
}

export async function readServerError(
  res: Response,
  fallback: string,
  strict = false,
  context: ErrorContext = 'diagnostic',
): Promise<string> {
  let reason: string | undefined;
  try {
    const data = (await res.json()) as { error?: { code?: unknown; message?: unknown } };
    const code = typeof data?.error?.code === 'string' ? data.error.code : '';
    const detail = safeDetail(code, data?.error?.message);
    if (code === 'dns_incompatible') {
      const hint = dnsIncompatibilityHint(strict, context === 'short-link' ? context : 'diagnostic');
      return /\p{Script=Han}/u.test(detail) ? hint + ' ' + detail : hint;
    }
    reason = localizedReason(code, detail, context);
    if (!reason && detail) reason = fallback + '（' + detail + '）';
  } catch {
    // A proxy may send a plain-text error with a valid Retry-After header.
  }
  const retry = retryMessage(res, reason);
  if (retry) return retry;
  if (res.status >= 500) return (reason || fallback) + ' 请稍后重试。';
  return reason || fallback;
}
