/**
 * Every target below is accepted by the locked SubConverter-Extended backend.
 * `accent` is the client-specific colour used by the client target indicator dot.
 * Values are passed to the backend verbatim, so Surge keeps its two parameters.
 *
 * Protocol-only targets (ss, ssr, v2ray, vless, trojan, hysteria2) are omitted:
 * they return a 400 for subscriptions that do not contain that exact protocol.
 */
export const TARGET_OPTIONS = Object.freeze([
  { value: 'clash', common: true, text: 'Mihomo', accent: '#d4f25a', latest: true },
  { value: 'stash', common: true, text: 'Stash', accent: '#7cc7ff', latest: true },
  { value: 'surge&ver=6', common: true, text: 'Surge 6', accent: '#ff8a5c', latest: true },
  { value: 'quanx', common: true, text: 'Quantumult X', accent: '#ff9dc0', latest: true },
  { value: 'loon', common: true, text: 'Loon', accent: '#c9a7ff', latest: true },
  { value: 'singbox', common: true, text: 'Sing-box', accent: '#f0c063', latest: true },
  { value: 'surfboard', text: 'Surfboard', accent: '#6fe0d0', latest: true },
  { value: 'shadowrocket', text: 'Shadowrocket', accent: '#8fa8ff', latest: true },
  { value: 'v2rayn', text: 'v2rayN', accent: '#5fd3ae', latest: true },
  { value: 'v2rayng', text: 'v2rayNG', accent: '#9ae66e', latest: true },
  { value: 'mixed', text: '通用分享链接', accent: '#cfcdc5', latest: true },
  { value: 'clashr', text: 'ClashR（兼容）', accent: '#b9b2a4', latest: false },
  { value: 'quan', text: 'Quantumult（兼容）', accent: '#b9b2a4', latest: false },
  { value: 'surge&ver=4', text: 'Surge 4（兼容）', accent: '#b9b2a4', latest: false },
]);

export const LATEST_TARGETS = Object.freeze(TARGET_OPTIONS.filter((option) => option.latest));
export const LEGACY_TARGETS = Object.freeze(TARGET_OPTIONS.filter((option) => !option.latest));

const MORE_CONFIG_DEFAULTS = Object.freeze({
  include: '',
  exclude: '',
  emoji: true,
  udp: true,
  sort: false,
  scv: false,
  list: false,
});

export const createDefaultMoreConfig = () => ({ ...MORE_CONFIG_DEFAULTS });
