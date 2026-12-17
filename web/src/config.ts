import type { MenuItem, RemotePreset, RuntimeConfig } from './types';

const defaults: RuntimeConfig = {
  apiUrl: '',
  shortLinksEnabled: false,
  managedLinksEnabled: false,
  managedSnapshotsEnabled: false,
  customBackendEnabled: true,
  turnstileSiteKey: '',
  menuItem: [
    {
      title: 'GitHub',
      link: 'https://github.com/keleyaa/subweb',
      target: '_blank',
    },
  ],
  remoteConfigOptions: [
    {
      value: 'https://raw.githubusercontent.com/ACL4SSR/ACL4SSR/master/Clash/config/ACL4SSR_Online.ini',
      text: 'ACL4SSR Online',
    },
    {
      value: 'https://raw.githubusercontent.com/ACL4SSR/ACL4SSR/master/Clash/config/ACL4SSR_Online_Full.ini',
      text: 'ACL4SSR Online Full',
    },
    {
      value: 'https://raw.githubusercontent.com/FDUZS/subconverter-config/main/config.ini',
      text: 'FDUZS 流媒体与 AI',
    },
  ],
};

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function isMenuItem(value: unknown): value is MenuItem {
  return isRecord(value) && typeof value.title === 'string' && typeof value.link === 'string' &&
    (value.target === undefined || typeof value.target === 'string');
}

function isRemotePreset(value: unknown): value is RemotePreset {
  return isRecord(value) && typeof value.value === 'string' && typeof value.text === 'string';
}

export function loadRuntimeConfig(): RuntimeConfig {
  const input = window.__SUBWEB_CONFIG__;
  if (input === undefined || input === null) return { ...defaults };
  if (!isRecord(input)) {
    console.warn('运行配置格式无效，已使用默认设置。');
    return { ...defaults };
  }

  let invalid = false;
  const stringValue = (key: 'apiUrl' | 'turnstileSiteKey'): string => {
    if (input[key] === undefined) return defaults[key];
    if (typeof input[key] === 'string') return input[key];
    invalid = true;
    return defaults[key];
  };
  const booleanValue = (key: 'shortLinksEnabled' | 'managedLinksEnabled' | 'managedSnapshotsEnabled' | 'customBackendEnabled'): boolean => {
    if (input[key] === undefined) return defaults[key];
    if (typeof input[key] === 'boolean') return input[key];
    invalid = true;
    return defaults[key];
  };

  let menuItem = defaults.menuItem;
  if (input.menuItem !== undefined) {
    if (Array.isArray(input.menuItem) && input.menuItem.every(isMenuItem)) menuItem = input.menuItem;
    else invalid = true;
  }
  let remoteConfigOptions = defaults.remoteConfigOptions;
  if (input.remoteConfigOptions !== undefined) {
    if (Array.isArray(input.remoteConfigOptions) && input.remoteConfigOptions.every(isRemotePreset)) remoteConfigOptions = input.remoteConfigOptions;
    else invalid = true;
  }
  let conversionMaxRequestBytes: number | undefined;
  if (input.conversionMaxRequestBytes !== undefined) {
    if (typeof input.conversionMaxRequestBytes === 'number' && Number.isSafeInteger(input.conversionMaxRequestBytes) && input.conversionMaxRequestBytes > 0) {
      conversionMaxRequestBytes = input.conversionMaxRequestBytes;
    } else invalid = true;
  }
  const config: RuntimeConfig = {
    apiUrl: stringValue('apiUrl'),
    shortLinksEnabled: booleanValue('shortLinksEnabled'),
    managedLinksEnabled: booleanValue('managedLinksEnabled'),
    managedSnapshotsEnabled: booleanValue('managedSnapshotsEnabled'),
    customBackendEnabled: booleanValue('customBackendEnabled'),
    turnstileSiteKey: stringValue('turnstileSiteKey'),
    conversionMaxRequestBytes,
    menuItem,
    remoteConfigOptions,
  };
  if (invalid) console.warn('部分运行配置无效，已使用默认设置。');
  return config;
}
