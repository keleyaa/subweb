import { describe, expect, it } from 'vitest';
import {
  LATEST_TARGETS,
  LEGACY_TARGETS,
  TARGET_OPTIONS,
  createDefaultMoreConfig,
} from '../../../src/features/conversion/options';

const BACKEND_LATEST_TARGETS = [
  'clash',
  'stash',
  'surge&ver=6',
  'quanx',
  'loon',
  'singbox',
  'surfboard',
  'shadowrocket',
  'v2rayn',
  'v2rayng',
  'mixed',
];

describe('conversion options', () => {
  it('offers the latest client targets supported by the locked backend', () => {
    expect(LATEST_TARGETS.map((option) => option.value)).toEqual(BACKEND_LATEST_TARGETS);
    expect(LATEST_TARGETS.map((option) => option.text)).toEqual([
      'Mihomo',
      'Stash',
      'Surge 6',
      'Quantumult X',
      'Loon',
      'Sing-box',
      'Surfboard',
      'Shadowrocket',
      'v2rayN',
      'v2rayNG',
      '通用分享链接',
    ]);
  });

  it('keeps primary choices to six while leaving every latest target reachable', () => {
    expect(TARGET_OPTIONS.filter((option) => option.common).map((option) => option.value)).toEqual([
      'clash',
      'stash',
      'surge&ver=6',
      'quanx',
      'loon',
      'singbox',
    ]);
    expect(TARGET_OPTIONS.length).toBe(14);
    expect(TARGET_OPTIONS.filter((option) => option.common).length).toBe(6);
  });

  it('assigns a distinct readable accent to every latest client family', () => {
    const accents = LATEST_TARGETS.map((option) => option.accent);

    expect(new Set(accents).size).toBe(LATEST_TARGETS.length);
    for (const accent of accents) {
      expect(accent).toMatch(/^#[0-9a-f]{6}$/u);
    }
    expect(LATEST_TARGETS.find((option) => option.value === 'clash')?.accent).toBe('#d4f25a');
    expect(LATEST_TARGETS.find((option) => option.value === 'surge&ver=6')?.accent).toBe('#ff8a5c');
    expect(LATEST_TARGETS.find((option) => option.value === 'stash')?.accent).toBe('#7cc7ff');
  });

  it('keeps legacy compatibility targets out of the latest list', () => {
    expect(LEGACY_TARGETS.map((option) => option.value)).toEqual([
      'clashr',
      'quan',
      'surge&ver=4',
    ]);
  });

  it('does not expose protocol-only targets that fail on mixed subscriptions', () => {
    const values = TARGET_OPTIONS.map((option) => option.value);

    for (const target of ['hysteria2', 'vless', 'trojan', 'ss', 'ssr', 'v2ray']) {
      expect(values).not.toContain(target);
    }
  });

  it('creates independent more-config defaults', () => {
    const first = createDefaultMoreConfig();
    const second = createDefaultMoreConfig();

    expect(first).toEqual({
      include: '',
      exclude: '',
      emoji: true,
      udp: true,
      sort: false,
      scv: false,
      list: false,
    });
    expect(first).not.toBe(second);

    first.include = 'HK';
    expect(second.include).toBe('');
  });
});
