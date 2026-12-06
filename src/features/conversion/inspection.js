const formats = Object.freeze({ mihomo: 'Mihomo 完整配置', singbox: 'sing-box 配置', surge: 'Surge 配置', nodes: '节点订阅', provider: '含 Provider 引用的配置' });
const states = Object.freeze({ kept: '保留', changed: '变更', dropped: '丢弃', unsupported: '目标不支持', unknown: '无法判断' });
const sourceStates = Object.freeze({ parsed: '已识别', unrecognized: '未识别格式', blocked: '地址不允许', unavailable: '读取失败' });
const clientFormats = Object.freeze({ clash: 'mihomo', singbox: 'singbox' });

const label = (catalog, key) => typeof key === 'string' && Object.hasOwn(catalog, key) ? catalog[key] : '';
const count = (n) => Number.isInteger(n) && n >= 0 && n <= 100_000 ? n : null;

export function normalizeInspection(value) {
  if (value?.inspection !== 1 || !Array.isArray(value.sources) || value.sources.length < 1 || value.sources.length > 4) return null;
  const sources = value.sources.map((source, index) => ({
    number: index + 1,
    status: label(sourceStates, source?.status) || '无法判断',
    parsed: source?.status === 'parsed' && Boolean(label(formats, source?.kind)),
    readFailed: source?.status === 'unavailable',
    kind: label(formats, source?.kind) ? source.kind : '',
    format: label(formats, source?.kind),
    nodes: count(source?.nodes),
    deferred: source?.deferred === true,
  }));
  const expiry = sources.length === 1 ? value.sources[0]?.expiresAt : null;
  const expiresAt = Number.isInteger(expiry) && expiry >= 946684800 && expiry <= 4102444800 ? expiry : null;
  const usage = sources.length === 1 ? value.sources[0]?.traffic : null;
  const traffic = Number.isSafeInteger(usage?.used) && usage.used >= 0 && Number.isSafeInteger(usage?.total) && usage.total > 0
    ? { used: usage.used, total: usage.total }
    : null;
  const format = label(formats, value.output?.kind);
  const changes = value.changes && value.outputStatus === 'parsed'
    ? { duplicates: count(value.changes.duplicates), rulesAdded: count(value.changes.rulesAdded) }
    : null;
  return {
    sources,
    expiresAt,
    traffic,
    format,
    outputParsed: value.outputStatus === 'parsed' && Boolean(format),
    nodes: count(value.output?.nodes),
    deferred: value.output?.deferred === true,
    comparison: ['dns', 'ech', 'rules'].map((key) => label(states, value.comparison?.[key]) || states.unknown),
    missingNodes: count(value.comparison?.missingNodes),
    changes,
  };
}

export function canUseOriginal(report, target) {
  const sources = report?.sources;
  if (!sources || sources.length !== 1 || !sources[0].parsed) return false;
  return sources[0].kind === clientFormats[target];
}

export function nativeOverlayUrl(result, original, direct, dedupe) {
  const url = new URL(result);
  url.search = new URLSearchParams({ target: 'clash', url: original, native: '1' }).toString();
  if (direct) url.searchParams.set('direct', direct);
  if (dedupe) url.searchParams.set('dedupe', '1');
  return url.toString();
}
