const dnsLabels = new Map([
  ['not_applicable', '不适用'],
  ['default', '使用目标默认 DNS'],
  ['preserved', '已完整保留'],
  ['translated', '已转换为目标格式'],
  ['dns_policy_dropped', '已省略源 DNS 分流策略'],
  ['dns_hosts_dropped', '已省略源 DNS hosts 映射'],
  ['dns_resolver_replaced', '源解析器已替换为目标默认 DNS'],
  ['dns_group_approximated', 'DNS 出站组已采用近似映射'],
  ['dns_pool_approximated', '解析器池采用近似实现'],
]);

const sourceLabels = new Map([
  ['mihomo', 'Mihomo / Clash 配置'],
  ['singbox', 'sing-box 配置'],
  ['surge', 'Surge 配置'],
  ['uri', '节点链接'],
  ['mixed', '混合格式'],
]);

export function dnsStatusLabel(status: string): string {
  return dnsLabels.get(status) ?? status;
}

export function sourceFormatLabel(format: string): string {
  return sourceLabels.get(format) ?? format;
}

export function sourceFormatBadge(format: string, providerMode: boolean): string {
  if (providerMode || !format?.trim()) return '客户端直连拉取';
  return '源格式：' + sourceFormatLabel(format);
}

export type DNSHintContext = 'diagnostic' | 'short-link';

export function isStrictParam(value: string | null): boolean {
  return value === '1' || value?.toLowerCase() === 'true';
}

export function dnsIncompatibilityHint(strict: boolean, context: DNSHintContext = 'diagnostic'): string {
  const retry = '更换目标客户端，或关闭「保留机场私有 DNS / ECH」后重新生成。';
  const action = context === 'short-link' ? '重新生成订阅链接后再生成短链' : '重新生成链接并查看诊断';
  return strict
    ? `请先取消勾选「严格保留 DNS 分流」，${action}。若仍然失败，请${retry}`
    : `目标客户端无法保留当前订阅的 DNS 设置。请${retry}`;
}

export function dnsStrictModeHint(status: string): string {
  switch (status) {
    case 'dns_policy_dropped':
    case 'dns_hosts_dropped':
    case 'dns_group_approximated':
    case 'dns_pool_approximated':
    case 'dns_resolver_replaced':
      return '当前 DNS 配置已采用近似处理，勾选严格 DNS 后，无法完整保留的设置会使转换被拒绝。';
    default:
      return '';
  }
}
