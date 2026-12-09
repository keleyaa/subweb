import defaultPolicy from '../../../deploy/subconverter/policy/default.ini?raw';
import stashBase from '../../../deploy/subconverter/policy/stash.yaml?raw';
import { domainName } from '../url/httpUrl.js';

const SOURCE = 'Subweb-Source';
const GROUP = 'Subweb';
const INTERVAL = 3600;

const configs = Object.freeze({
  clash: { filename: 'subweb-mihomo.yaml', sourceFormat: 'Mihomo 兼容的节点订阅', render: providerYaml },
  stash: { filename: 'subweb-stash.yaml', sourceFormat: 'Stash Provider YAML（包含 proxies 列表）', render: stashProviderYaml },
  loon: {
    filename: 'subweb-loon.conf', sourceFormat: 'Loon 兼容的节点文本或分享链接列表',
    render: (url) => `[General]\n\n[Remote Proxy]\n${SOURCE} = ${url},enabled=true\n\n[Proxy Group]\n${GROUP} = select,DIRECT,${SOURCE}\n\n[Rule]\nFINAL,${GROUP}\n`,
  },
  quanx: {
    filename: 'subweb-quantumult-x.conf', sourceFormat: 'Quantumult X 兼容的远程节点资源',
    render: (url) => `[general]\n\n[policy]\nstatic=${GROUP},direct,resource-tag-regex=^${SOURCE}$\n\n[server_remote]\n${url}, tag=${SOURCE}, update-interval=${INTERVAL}, enabled=true\n\n[filter_local]\nfinal,${GROUP}\n`,
  },
  'surge&ver=6': { filename: 'subweb-surge6.conf', sourceFormat: 'Surge 原生节点定义或完整的 Surge 配置', render: policyPath },
  surfboard: { filename: 'subweb-surfboard.conf', sourceFormat: 'Surfboard 原生节点定义或完整的 Surfboard 配置', render: policyPath },
});

function providerYaml(url) {
  return `mode: rule\nproxy-providers:\n  ${SOURCE}:\n    type: http\n    url: ${JSON.stringify(url)}\n    interval: ${INTERVAL}\nproxy-groups:\n  - name: ${GROUP}\n    type: select\n    proxies: [DIRECT]\n    use: [${SOURCE}]\nrules:\n  - MATCH,${GROUP}\n`;
}

function stashProviderYaml(url) {
  const groups = [];
  const rules = [];
  for (const line of defaultPolicy.split(/\r?\n/u)) {
    if (line.startsWith('custom_proxy_group=')) {
      const [name, type, ...members] = line.slice('custom_proxy_group='.length).split('`');
      const fixed = members.filter(m => m.startsWith('[]')).map(m => m.slice(2));
      const patterns = members.filter(m => !m.startsWith('[]'));
      if (type !== 'select' || patterns.length > 1) throw new Error('不支持的 Stash 默认策略组');
      groups.push(`  - name: ${JSON.stringify(name)}`, '    type: select');
      if (fixed.length) groups.push(`    proxies: ${JSON.stringify(fixed)}`);
      if (patterns.length) {
        groups.push(`    use: [${SOURCE}]`);
        if (patterns[0] !== '.*') groups.push(`    filter: ${JSON.stringify(patterns[0])}`);
      }
    } else if (line.startsWith('ruleset=')) {
      const entry = /^ruleset=([^,]+),\[\](.+)$/u.exec(line);
      if (!entry) throw new Error('Stash 默认规则必须为内联规则');
      const [, policy, match] = entry;
      const rule = match === 'FINAL'
        ? `MATCH,${policy}`
        : match.endsWith(',no-resolve')
          ? `${match.slice(0, -',no-resolve'.length)},${policy},no-resolve`
          : `${match},${policy}`;
      rules.push(`  - ${JSON.stringify(rule)}`);
    }
  }
  return `${stashBase.trimEnd()}\n${rules.join('\n')}\nproxy-providers:\n  ${SOURCE}:\n    type: http\n    url: ${JSON.stringify(url)}\n    interval: ${INTERVAL}\nproxy-groups:\n${groups.join('\n')}\n`;
}

function policyPath(url) {
  return `[General]\n\n[Proxy Group]\n${GROUP} = select,DIRECT,policy-path=${url},update-interval=${INTERVAL}\n\n[Rule]\nFINAL,${GROUP}\n`;
}

function getSourceUrl(input) {
  const source = typeof input === 'string' ? input.trim() : '';
  if (source.length > 4096 || !/^https:\/\/[^/]/iu.test(source) || /[\s\p{C}\\|#]/u.test(source) ||
      /%(?![\da-f]{2})|%(?:[01][\da-f]|7f)/iu.test(source)) return '';
  try {
    const url = new URL(source);
    const authority = source.slice(8).split(/[/?]/u, 1)[0];
    const host = url.hostname;
    return domainName(host) && !/(?:^|\.)(?:localhost|local|internal|home\.arpa)$/iu.test(host) && !authority.includes('@') ? source : '';
  } catch {
    return '';
  }
}

export function getDirectTarget(target) {
  return Object.hasOwn(configs, target) ? configs[target] : null;
}

export function createDirectConfig(target, input) {
  const config = getDirectTarget(target);
  const source = getSourceUrl(input);
  if (!config || !source) return null;
  // In line-based formats these characters can become parameter or comment separators.
  if (target !== 'clash' && target !== 'stash' && /[,;'"[\]{}]/u.test(source)) return null;
  return { filename: config.filename, content: config.render(source) };
}

export function downloadLocalFile({ filename, content }) {
  const url = URL.createObjectURL(new Blob([content], { type: 'text/plain;charset=utf-8' }));
  const link = document.createElement('a');
  link.download = filename;
  link.href = url;
  try {
    link.click();
  } finally {
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  }
}
