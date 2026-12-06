import { domainName } from '../url/httpUrl.js';

const SOURCE = 'Subweb-Source';
const GROUP = 'Subweb';
const INTERVAL = 3600;

const configs = Object.freeze({
  clash: { filename: 'subweb-mihomo.yaml', sourceFormat: 'Mihomo 兼容的节点订阅', render: providerYaml },
  stash: { filename: 'subweb-stash.yaml', sourceFormat: 'Stash Provider YAML（包含 proxies 列表）', render: providerYaml },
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
  if (config.render !== providerYaml && /[,;'"[\]{}]/u.test(source)) return null;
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
