export interface MenuItem {
  title: string;
  link: string;
  target?: string;
}

export interface RemotePreset {
  value: string;
  text: string;
}

export interface RuntimeConfig {
  apiUrl: string;
  shortLinksEnabled: boolean;
  managedLinksEnabled: boolean;
  managedSnapshotsEnabled: boolean;
  customBackendEnabled: boolean;
  conversionMaxRequestBytes?: number;
  turnstileSiteKey: string;
  menuItem: MenuItem[];
  remoteConfigOptions: RemotePreset[];
}

export type TargetGroup = 'common' | 'extra';

export interface TargetOption {
  value: string;
  label: string;
  accent: string;
  group: TargetGroup;
  importHint: string;
}

export interface AdvancedOptions {
  include: string;
  exclude: string;
  emoji: boolean;
  udp: boolean | null;
  scv: boolean | null;
  sort: boolean;
  list: boolean;
  preserve: boolean;
  strict: boolean;
  ruleSet: boolean;
  providerMode: boolean;
}

export interface ConversionParams {
  rawUrls: string;
  target: string;
  apiUrl: string;
  defaultApiUrl?: string;
  customBackendEnabled?: boolean;
  conversionMaxRequestBytes?: number;
  isManualRemoteConfig?: boolean;
  remoteConfig?: string;
  include?: string;
  exclude?: string;
  emoji?: boolean;
  udp?: boolean | null;
  scv?: boolean | null;
  sort?: boolean;
  list?: boolean;
  preserve?: boolean;
  strict?: boolean;
  providerMode?: boolean;
  ruleSet?: boolean;
}

export type ConversionErrorField = 'url' | 'config' | 'api' | 'include' | 'exclude' | 'target' | 'provider';

export type ConversionUrlResult =
  | { ok: true; url: string; api: string }
  | { ok: false; field: ConversionErrorField; message: string };

export interface ShortLinkResponse {
  code: string;
  shortUrl: string;
  expiresAt: string;
}

export interface TurnstileChallengePayload {
  provider: 'turnstile';
  siteKey: string;
}

export interface InspectionTraffic {
  usedBytes: number;
  totalBytes: number;
  expireUnix?: number;
}

export interface FilteredNodeInfo {
  code?: string;
  name: string;
  protocol: string;
  reason: string;
}

export type DnsInspectionStatus =
  | 'preserved'
  | 'translated'
  | 'dns_pool_approximated'
  | 'dns_policy_dropped'
  | 'dns_hosts_dropped'
  | 'dns_resolver_replaced'
  | 'dns_group_approximated'
  | 'default'
  | 'not_applicable';

export interface InspectionReport {
  inspection: number;
  target?: string;
  sourceFormat: string;
  inputNodes: number;
  outputNodes: number;
  protocolCounts: Record<string, number>;
  traffic?: InspectionTraffic | null;
  dnsStatus: DnsInspectionStatus;
  echInputNodes: number;
  echOutputNodes: number;
  filteredNodes?: FilteredNodeInfo[];
  providerMode: boolean;
  warnings?: string[];
}

export interface HostedLinkState {
  url: string;
  ownerToken?: string;
  expiresAt: number;
  lastResult: 'never' | 'live' | 'error' | 'failed' | 'rejected' | (string & {});
  lastChecked?: number;
  lastSuccess?: number;
  keepSnapshot?: boolean;
  snapshotAvailable?: boolean;
  snapshotTooLarge?: boolean;
  revoked?: boolean;
}
