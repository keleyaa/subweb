import { isAlias, isMap, isScalar, isSeq, parseDocument, visit } from 'yaml';
import { domainName } from '../url/httpUrl.js';
import { toSingBox } from './mihomoSingBox.js';

export const MAX_LOCAL_CONFIG_BYTES = 512 * 1024;

function readProfile(rawSource) {
  if (typeof rawSource !== 'string') throw new Error('yaml');
  if (rawSource.length > MAX_LOCAL_CONFIG_BYTES || new TextEncoder().encode(rawSource).length > MAX_LOCAL_CONFIG_BYTES) throw new Error('size');
  const source = rawSource.replace(/^\uFEFF/u, '');
  let document;
  try {
    document = parseDocument(source, { schema: 'core', stringKeys: true });
    if (document.errors.length || document.warnings.length || document.directives.yaml.version !== '1.2') throw new Error('yaml');
    // 不解析别名、特殊标签或合并键，避免两款解析器对同一份输入产生不同解释。
    visit(document, (_key, node) => {
      if (isAlias(node) || node?.anchor || node?.tag || node?.key?.value === '<<') throw new Error('yaml');
    });
  } catch {
    throw new Error('yaml');
  }
  if (!isMap(document.contents) || ![undefined, 'rule'].includes(document.get('mode'))) throw new Error('profile');
  const rules = document.get('rules', true);
  const proxies = document.get('proxies', true);
  const providers = document.get('proxy-providers', true);
  if (!isSeq(rules) || !rules.items.length || !rules.items.every((item) => isScalar(item) && typeof item.value === 'string') ||
      !(isSeq(proxies) && proxies.items.length || isMap(providers) && providers.items.length)) throw new Error('profile');
  return { document, rules, source };
}

export function exportMihomoOverlay(rawSource, domain) {
  const { rules, source } = readProfile(rawSource);
  const host = domainName(domain.trim());
  if (!host) throw new Error('domain');

  const rule = `DOMAIN,${host},DIRECT`;
  let content = source;
  if (rules.items[0].value !== rule) {
    const start = rules.items[0].range[0];
    if (rules.flow) {
      content = source.slice(0, start) + `${JSON.stringify(rule)}, ` + source.slice(start);
    } else {
      const lineStart = source.lastIndexOf('\n', start - 1) + 1;
      const indent = /^( *)- +$/u.exec(source.slice(lineStart, start))?.[1];
      // 只在明确的列表行插入，不重新序列化原始 DNS、ECH 或其他字段。
      if (indent === undefined || /^[>|]/u.test(source.slice(start))) throw new Error('yaml');
      const newline = source.match(/\r?\n/u)?.[0] ?? '\n';
      content = source.slice(0, lineStart) + `${indent}- ${JSON.stringify(rule)}${newline}` + source.slice(lineStart);
    }
  }
  return { filename: 'subweb-mihomo-overlay.yaml', content };
}

export function exportSingBox(rawSource) {
  const { document } = readProfile(rawSource);
  let config;
  try {
    config = document.toJS({ maxAliasCount: 0 });
  } catch {
    throw new Error('yaml');
  }
  return { filename: 'subweb-sing-box.json', content: `${JSON.stringify(toSingBox(config), null, 2)}\n` };
}
