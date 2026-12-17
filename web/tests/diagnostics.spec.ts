import { expect, it } from 'vitest';
import { dnsIncompatibilityHint, dnsStatusLabel, dnsStrictModeHint, isStrictParam, sourceFormatLabel } from '../src/lib/diagnostics';

it('uses the server boolean spellings for strict DNS hints', () => {
  for (const value of ['1', 'true', 'TRUE', 'TrUe']) {
    const strict = isStrictParam(new URLSearchParams({ strict: value }).get('strict'));
    expect(dnsIncompatibilityHint(strict)).toContain('取消勾选「严格保留 DNS 分流」');
    expect(dnsIncompatibilityHint(strict, 'short-link')).toContain('重新生成订阅链接后再生成短链');
  }
  for (const value of [null, '', '0', 'false', 'FALSE', 'yes', 'true ']) {
    expect(isStrictParam(value)).toBe(false);
  }
});

it('explains source format and DNS omissions while preserving unknown diagnostics', () => {
  expect(dnsStatusLabel('dns_policy_dropped')).toBe('已省略源 DNS 分流策略');
  expect(dnsStatusLabel('dns_hosts_dropped')).toBe('已省略源 DNS hosts 映射');
  expect(dnsStatusLabel('dns_resolver_replaced')).toBe('源解析器已替换为目标默认 DNS');
  expect(dnsStatusLabel('dns_group_approximated')).toBe('DNS 出站组已采用近似映射');
  expect(dnsStatusLabel('future_status')).toBe('future_status');
  expect(sourceFormatLabel('mixed')).toBe('混合格式');
  expect(sourceFormatLabel('future_format')).toBe('future_format');
});

it('suggests relaxing strict mode before disabling DNS preservation', () => {
  const hint = dnsIncompatibilityHint(true);
  expect(hint).toContain('取消勾选「严格保留 DNS 分流」');
  expect(hint.indexOf('严格保留 DNS 分流')).toBeLessThan(hint.indexOf('保留机场私有 DNS / ECH'));
  expect(dnsIncompatibilityHint(false)).not.toContain('严格保留 DNS 分流');
});

it('suggests relaxing strict mode when short-link creation reports DNS incompatibility', () => {
  const hint = dnsIncompatibilityHint(true, 'short-link');
  expect(hint).toContain('取消勾选「严格保留 DNS 分流」');
  expect(hint).toContain('短链');
});

it.each([
  'dns_policy_dropped', 'dns_hosts_dropped', 'dns_group_approximated',
  'dns_pool_approximated', 'dns_resolver_replaced',
])('explains strict-mode rejection for %s', (status) => {
  expect(dnsStrictModeHint(status)).toContain('严格 DNS');
  expect(dnsStrictModeHint(status)).toContain('拒绝');
});

it.each(['default', 'preserved', 'translated', 'not_applicable', 'future_status'])('omits strict-mode hints for %s', (status) => {
  expect(dnsStrictModeHint(status)).toBe('');
});
