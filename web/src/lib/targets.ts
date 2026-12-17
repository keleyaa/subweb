import type { TargetOption } from '../types';

export const TARGET_OPTIONS: readonly TargetOption[] = Object.freeze([
  {
    value: 'clash',
    label: 'Mihomo',
    accent: '#5e96ff',
    group: 'common',
    importHint: '在 Mihomo / Clash Verge 配置管理中从 URL 导入并启用；转换会尽可能保留或补齐私有 DNS 与 ECH。',
  },
  {
    value: 'stash',
    label: 'Stash',
    accent: '#38bdf8',
    group: 'common',
    importHint: '在 iOS / macOS 的 Stash 中从 URL 下载配置。使用内置规则时可开启精简规则集，按需加载 YAML 规则提供者。',
  },
  {
    value: 'surge&ver=6',
    label: 'Surge 6',
    accent: '#fb923c',
    group: 'common',
    importHint: '在 Surge 6 中从 URL 安装配置；原生支持 AnyTLS、TUIC v5 与 Hy2 端口跳跃（官方不支持 VLESS）。',
  },
  {
    value: 'quanx',
    label: 'Quantumult X',
    accent: '#f472b6',
    group: 'common',
    importHint: '在 Quantumult X 资源引用中添加转换后的订阅链接并更新。',
  },
  {
    value: 'loon',
    label: 'Loon',
    accent: '#a78bfa',
    group: 'common',
    importHint: '在 Loon 配置或订阅中从 URL 导入远程配置并刷新策略组。',
  },
  {
    value: 'singbox',
    label: 'Sing-box',
    accent: '#fbbf24',
    group: 'common',
    importHint: '面向 sing-box 1.14 / 1.15 标准结构输出，自动生成强类型 DNS domain_resolver 与 PEM ECH。',
  },
  {
    value: 'surfboard',
    label: 'Surfboard',
    accent: '#2dd4bf',
    group: 'extra',
    importHint: '在 Android Surfboard 中从 URL 导入远程配置并启用。',
  },
  {
    value: 'shadowrocket',
    label: 'Shadowrocket',
    accent: '#818cf8',
    group: 'extra',
    importHint: '在 Shadowrocket 添加节点订阅（含流量与到期状态提示行）；纯节点订阅不包含全局 DNS 模板。',
  },
  {
    value: 'v2rayn',
    label: 'v2rayN',
    accent: '#34d399',
    group: 'extra',
    importHint: '在 v2rayN 订阅分组中粘贴转换链接并更新当前分组订阅。',
  },
  {
    value: 'v2rayng',
    label: 'v2rayNG',
    accent: '#4ade80',
    group: 'extra',
    importHint: '在 Android v2rayNG 订阅设置中添加链接并更新订阅。',
  },
  {
    value: 'mixed',
    label: '通用分享链接',
    accent: '#94a3b8',
    group: 'extra',
    importHint: '输出 Base64 编码的跨协议节点 URI 列表，可导入任意支持节点订阅的客户端。',
  },
  {
    value: 'clashr',
    label: 'ClashR（兼容）',
    accent: '#9ca3af',
    group: 'extra',
    importHint: '面向旧版 ClashR 分支的兼容格式，仅保留传统协议节点。',
  },
  {
    value: 'quan',
    label: 'Quantumult（兼容）',
    accent: '#9ca3af',
    group: 'extra',
    importHint: '面向初代 Quantumult 的兼容格式，新设备建议改选 Quantumult X。',
  },
  {
    value: 'surge&ver=4',
    label: 'Surge 4（兼容）',
    accent: '#9ca3af',
    group: 'extra',
    importHint: '面向旧版 Surge 4 的兼容配置格式，现代协议建议升级使用 Surge 6。',
  },
]);

export const COMMON_TARGETS: readonly TargetOption[] = Object.freeze(
  TARGET_OPTIONS.filter((item) => item.group === 'common'),
);

export const EXTRA_TARGETS: readonly TargetOption[] = Object.freeze(
  TARGET_OPTIONS.filter((item) => item.group === 'extra'),
);

export function findTargetOption(value: string): TargetOption {
  return TARGET_OPTIONS.find((item) => item.value === value) ?? TARGET_OPTIONS[0];
}

export function ruleSetDisabledReason(target: string, list: boolean, remoteConfig: string): string {
  if (list || isShareListTarget(target)) return '节点列表不包含分流规则';
  if (!['clash', 'stash', 'singbox'].includes(target)) return '当前目标不支持精简规则集';
  if (remoteConfig.trim()) return '切换到内置规则后可用';
  return '';
}

export function isShareListTarget(target: string): boolean {
  return ['mixed', 'shadowrocket', 'v2rayn', 'v2rayng', 'quan'].includes(target);
}

export function btoaUrlSafe(input: string): string {
  const bytes = new TextEncoder().encode(input);
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_';
  let out = '';
  for (let i = 0; i < bytes.length; i += 3) {
    const b0 = bytes[i];
    const b1 = i + 1 < bytes.length ? bytes[i + 1] : 0;
    const b2 = i + 2 < bytes.length ? bytes[i + 2] : 0;
    const triple = (b0 << 16) | (b1 << 8) | b2;
    out += alphabet[(triple >> 18) & 0x3f];
    out += alphabet[(triple >> 12) & 0x3f];
    if (i + 1 < bytes.length) out += alphabet[(triple >> 6) & 0x3f];
    if (i + 2 < bytes.length) out += alphabet[triple & 0x3f];
  }
  return out;
}

export function buildClientDeepLink(
  target: string,
  subUrl: string,
): { label: string; href: string } | null {
  if (!subUrl || /[\s\p{C}]/u.test(subUrl)) return null;
  let nodeListOnly: boolean;
  try {
    const parsed = new URL(subUrl);
    if (parsed.protocol !== 'https:' && parsed.protocol !== 'http:') return null;
    const list = parsed.searchParams.get('list')?.toLowerCase();
    nodeListOnly = list === 'true' || list === '1';
  } catch {
    return null;
  }

  const configImportTargets = ['clash', 'clashr', 'stash', 'singbox', 'surge&ver=6', 'surge&ver=4', 'surfboard'];
  const nodeImportTargets = ['loon', 'quanx', 'quantumult-x'];
  if ((nodeListOnly && configImportTargets.includes(target)) || (!nodeListOnly && nodeImportTargets.includes(target))) {
    return null;
  }

  const encoded = encodeURIComponent(subUrl);
  switch (target) {
    case 'clash':
      return { label: '一键导入 Mihomo', href: `clash://install-config?url=${encoded}&name=Subweb` };
    case 'clashr':
      return { label: '一键导入 ClashR', href: `clash://install-config?url=${encoded}&name=Subweb` };
    case 'stash':
      return { label: '一键导入 Stash', href: `stash://install-config?url=${encoded}&name=Subweb` };
    case 'singbox':
      return {
        label: '一键导入 Sing-box',
        href: `sing-box://import-remote-profile?url=${encoded}#Subweb`,
      };
    case 'surge&ver=6':
      return { label: '一键导入 Surge 6', href: `surge:///install-config?url=${encoded}` };
    case 'surge&ver=4':
      return { label: '一键导入 Surge 4', href: `surge:///install-config?url=${encoded}` };
    case 'surfboard':
      return { label: '一键导入 Surfboard', href: `surfboard:///install-config?url=${encoded}` };
    case 'shadowrocket':
      return {
        label: '一键导入 Shadowrocket',
        href: `shadowrocket://add/sub://${btoaUrlSafe(subUrl)}?remark=Subweb`,
      };
    case 'loon':
      return { label: '一键导入 Loon', href: `loon://import?nodelist=${encoded}` };
    case 'quanx':
    case 'quantumult-x': {
      const payload = JSON.stringify({ server_remote: [`${subUrl}, tag=Subweb`] });
      return {
        label: '一键导入 Quantumult X',
        href: `quantumult-x:///add-resource?remote-resource=${encodeURIComponent(payload)}`,
      };
    }
    default:
      return null;
  }
}

// Move from a missing selection to the first or last visible target.
export function nextTargetIndex(index: number, delta: number, count: number): number {
  if (index < 0) return delta > 0 ? 0 : count - 1;
  return (index + delta + count) % count;
}
