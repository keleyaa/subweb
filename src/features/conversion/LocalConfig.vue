<template>
  <details class="local-config tool-drawer">
    <summary data-hint="在浏览器中处理 YAML 文件，不上传。">处理本地 Mihomo 配置（保留 DNS / ECH）</summary>
    <div class="drawer-body">
      <p>选择已保存的完整 YAML 文件。文件不上传、不自动保存；下载的配置可能含凭据，请勿分享。</p>
      <div class="local-fields">
        <label>
          处理方式
          <select data-hint="选择原格式覆写或有限的跨格式转换。" v-model="mode">
            <option value="overlay">Mihomo：只添加精确域名直连规则</option>
            <option value="singbox">sing-box：转换已支持的配置</option>
          </select>
        </label>
        <label>
          Mihomo YAML 文件（最大 512 KiB）
          <input type="file" data-hint="从设备选择一份完整的 Mihomo 配置。" accept=".yaml,.yml" @change="file = $event.target.files[0] ?? null" />
        </label>
        <label v-if="mode === 'overlay'">
          本地覆写：精确直连域名
          <input v-model.trim="domain" type="text" data-hint="只为这个精确域名添加直连规则。" maxlength="253" placeholder="example.test" @keydown.enter.prevent />
        </label>
      </div>
      <p v-if="mode === 'overlay'">只在规则列表最前面插入一条直连规则，其余内容不变。App 仍可能访问原配置已有的远程资源。</p>
      <p v-else>适用于 sing-box 1.14.7：只转换简单 DoH 与域名分流、TCP/TLS VLESS 和受支持的 ECH。复杂配置会拒绝转换，不省略不支持的设置。</p>
      <div class="drawer-actions">
        <button type="button" class="textbtn" :disabled="!file || busy || (mode === 'overlay' && !domain)" data-hint="在本地读取文件并检查能否导出。" @click="preview">预览本地处理</button>
        <button v-if="result" type="button" class="textbtn" data-hint="将处理结果另存为独立文件。" @click="downloadLocalFile(result)">下载本地配置</button>
      </div>
      <p v-if="message" role="status">{{ message }}</p>
    </div>
  </details>
</template>

<script setup>
import { onBeforeUnmount, ref, shallowRef, watch } from 'vue';
import { downloadLocalFile } from './directImport';

const messages = Object.freeze({
  size: '请选择不超过 512 KiB 的 YAML 文件。',
  yaml: '无法读取此 YAML：请使用单份 UTF-8 配置，不使用别名、合并键或特殊标签。',
  profile: '不是受支持的 Mihomo 完整配置，或包含无法转换的顶层设置（如代理组、外部资源、TUN）。',
  domain: '请输入一个精确域名，不含协议、通配符或端口。',
  dns: '无法保留这组 DNS 设置。当前仅支持单一默认 DoH、可选的精确域名和 +. 后缀策略，且不能启用系统 hosts；域名 DoH 需显式指定一个 IPv4 引导解析器。',
  node: '无法转换部分节点。当前只支持 TCP/TLS VLESS、IPv4 服务器地址、明确的 TLS 主机名，不支持 UDP、Reality 或其他传输。',
  ech: '无法等价保留这些 ECH 设置。请使用独立的内联 ECH 配置，或明确填写有效的 ECH 查询域名。',
  rules: '当前只转换 DOMAIN、DOMAIN-SUFFIX 和末尾 MATCH 规则，目标必须是 DIRECT 或已支持的内联节点。',
});
const file = shallowRef(null);
const result = shallowRef(null);
const mode = ref('overlay');
const domain = ref('');
const message = ref('');
const busy = ref(false);
let revision = 0;

function reset() {
  revision += 1;
  result.value = null;
  message.value = '';
  busy.value = false;
}
watch([file, mode, domain], reset, { flush: 'sync' });
onBeforeUnmount(reset);

async function preview() {
  if (!file.value || busy.value) return;
  reset();
  const attempt = revision;
  busy.value = true;
  try {
    const { exportMihomoOverlay, exportSingBox, MAX_LOCAL_CONFIG_BYTES } = await import('./localMihomo.js');
    if (attempt !== revision) return;
    if (file.value.size > MAX_LOCAL_CONFIG_BYTES) throw new Error('size');
    const buffer = await file.value.arrayBuffer();
    if (attempt !== revision) return;
    const source = new TextDecoder('utf-8', { fatal: true }).decode(buffer);
    if (mode.value === 'overlay') {
      result.value = exportMihomoOverlay(source, domain.value);
      message.value = result.value.content === source ? '首条规则已存在，其余配置保持原样。' : '将新增 1 条直连规则，其余配置保持原样。';
    } else {
      result.value = exportSingBox(source);
      message.value = '已生成 sing-box 配置。请在客户端中以独立配置验证 DNS 表现和 ECH 连通性。';
    }
  } catch (error) {
    if (attempt === revision) message.value = Object.hasOwn(messages, error?.message) ? messages[error.message] : messages.yaml;
  } finally {
    if (attempt === revision) busy.value = false;
  }
}
</script>

<style scoped>
.tool-drawer {
  min-width: 0;
  overflow-wrap: anywhere;
}

.tool-drawer + .tool-drawer {
  border-top: 1px solid var(--rule);
}

.tool-drawer summary {
  min-height: 46px;
  padding: 0 20px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  font: 500 13.5px/1.4 var(--sans);
  color: var(--ink-2);
  cursor: pointer;
  list-style: none;
  user-select: none;
  transition: color 140ms ease, background-color 140ms ease;
}

.tool-drawer summary::-webkit-details-marker {
  display: none;
}

.tool-drawer summary::after {
  content: '+';
  flex: none;
  color: var(--ink-3);
  font: 400 16px/1 var(--mono);
  transition: color 140ms ease;
}

.tool-drawer[open] summary {
  color: var(--ink);
}

.tool-drawer[open] summary::after {
  content: '−';
  color: var(--ink);
}

.tool-drawer summary:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: -2px;
}

.tool-drawer .drawer-body {
  display: grid;
  gap: 10px;
  justify-items: start;
  min-width: 0;
  padding: 4px 20px 18px;
  color: var(--ink-2);
  font: 400 13px/1.6 var(--sans);
}

.tool-drawer p {
  margin: 0;
}

.tool-drawer p[role='status'] {
  color: var(--ink);
  font-weight: 500;
}

.local-fields {
  display: grid;
  gap: 10px;
  width: 100%;
  min-width: 0;
}

.local-fields label {
  display: grid;
  gap: 6px;
  min-width: 0;
  color: var(--ink-2);
  font: 500 13px/1.35 var(--sans);
}

.local-fields input,
.local-fields select {
  width: min(100%, 28rem);
  background: var(--surface-inset);
  border: 1px solid var(--control-border);
  border-radius: 8px;
  padding: 8px 11px;
  color: var(--ink);
  font: 13.5px/1.4 var(--sans);
  outline: 0;
  transition: border-color 140ms ease;
}

.local-fields input::placeholder {
  color: var(--ink-3);
}

.local-fields input:focus,
.local-fields input:focus-visible,
.local-fields select:focus,
.local-fields select:focus-visible {
  border-color: var(--focus);
  outline: 2px solid color-mix(in srgb, var(--focus) 28%, transparent);
  outline-offset: 0;
}

.local-fields input[type='file'] {
  padding: 6px 8px;
  color: var(--ink-2);
  cursor: pointer;
}

.local-fields input[type='file']::file-selector-button {
  margin-inline-end: 10px;
  padding: 5px 11px;
  border: 1px solid var(--control-border);
  border-radius: 6px;
  background: var(--surface-elevated);
  color: var(--ink);
  cursor: pointer;
  font: 500 12.5px/1.3 var(--sans);
  transition: border-color 140ms ease, background-color 140ms ease;
}

.tool-drawer .drawer-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 16px;
}

.tool-drawer .textbtn {
  min-height: 36px;
  padding: 0 2px;
  border: 0;
  background: none;
  color: var(--ink-2);
  cursor: pointer;
  font: 500 13.5px/1 var(--sans);
  font-variant-numeric: tabular-nums;
  text-decoration: underline;
  text-decoration-color: var(--rule-strong);
  text-underline-offset: 4px;
  transition: color 140ms ease, text-decoration-color 140ms ease;
}

.tool-drawer .textbtn:disabled {
  color: var(--ink-3);
  text-decoration-color: var(--rule);
  cursor: default;
}

.tool-drawer .textbtn:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: 2px;
}

@media (hover: hover) and (pointer: fine) {
  .tool-drawer summary:hover {
    background: var(--hover);
    color: var(--ink);
    text-decoration: none;
  }

  .tool-drawer summary:hover::after {
    color: var(--ink);
  }

  .local-fields input[type='file']::file-selector-button:hover {
    border-color: var(--rule-strong);
    background: var(--hover);
  }

  .tool-drawer .textbtn:hover:not(:disabled) {
    color: var(--ink);
    text-decoration-color: var(--ink);
  }
}

@media (max-width: 700px) {
  .tool-drawer summary {
    padding: 0 16px;
  }

  .tool-drawer .drawer-body {
    padding: 4px 16px 16px;
  }
}

@media (prefers-contrast: more) {
  .tool-drawer .textbtn {
    text-decoration-color: var(--ink);
  }
}
</style>
