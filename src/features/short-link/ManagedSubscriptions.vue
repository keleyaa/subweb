<template>
  <details class="managed-links tool-drawer">
    <summary data-hint="查看托管链接的发布、轮换和撤销选项。">托管订阅链接</summary>
    <div class="drawer-body">
      <p>托管链接会在服务器保存转换参数。持有该链接的人可以获取订阅；管理令牌仅用于管理，请单独保存。</p>
      <div v-if="conversionUrl" class="drawer-section">
        <label for="managed-admin">发布令牌</label>
        <input id="managed-admin" data-hint="用于授权发布新的托管链接。" v-model.trim="adminToken" class="input" type="password" autocomplete="off" maxlength="64" />
        <label v-if="allowSnapshots" class="check" data-hint="允许服务器保留最近一次成功的配置。">
          <input v-model="keepSnapshot" type="checkbox" />失败时可返回上一份已保存的配置（包含敏感内容）
        </label>
        <button type="button" class="textbtn" :disabled="busy || !isToken(adminToken)" data-hint="在服务器保存转换参数并创建链接。" @click="manage('create')">发布托管链接</button>
      </div>
      <p v-if="newToken">管理令牌只在创建时返回。本页关闭后不再显示，请先复制另存。</p>
      <button v-if="newToken" type="button" class="textbtn" data-hint="将管理令牌复制到剪贴板，请单独保存。" @click="copy(newToken, '管理令牌')">复制管理令牌</button>
      <div class="drawer-section">
        <label for="managed-owner">管理令牌</label>
        <input id="managed-owner" data-hint="用于管理一条已发布的托管链接。" v-model.trim="ownerToken" class="input" type="password" autocomplete="off" maxlength="64" />
      </div>
      <div class="drawer-actions">
        <button type="button" class="textbtn" :disabled="busy || !isToken(ownerToken)" data-hint="向服务器查询最近一次刷新结果。" @click="manage('status')">查看刷新状态</button>
        <button type="button" class="textbtn" :disabled="busy || !isToken(ownerToken)" data-hint="确认轮换后，旧访问链接立即失效。" @click="confirmAction('rotate')">轮换访问链接</button>
        <button type="button" class="textbtn" :disabled="busy || !isToken(ownerToken)" data-hint="确认撤销后，该链接无法再使用。" @click="confirmAction('revoke')">撤销托管链接</button>
      </div>
      <div v-if="record" class="drawer-record">
        <p>刷新状态：{{ resultLabels[record.lastResult] || '未知' }}<template v-if="record.lastChecked"> · 最近检查 {{ date(record.lastChecked) }}</template></p>
        <p>最近成功：{{ record.lastSuccess ? date(record.lastSuccess) : '从未成功' }} · 链接有效期至 {{ date(record.expiresAt) }}</p>
        <p>配置快照：{{ record.snapshotEnabled ? '已启用' : '未启用' }}。状态在客户端拉取时更新，不后台轮询。</p>
        <button v-if="record.url" type="button" class="textbtn" data-hint="复制可供客户端导入的托管链接。" @click="copy(record.url, '托管链接')">复制托管链接</button>
      </div>
      <p v-if="message" role="status">{{ message }}</p>
    </div>
  </details>
</template>

<script setup>
import { onBeforeUnmount, ref, watch } from 'vue';
import { copyText } from '@/features/clipboard/copy';

const props = defineProps({ conversionUrl: { type: String, default: '' }, allowSnapshots: Boolean });
const adminToken = ref('');
const ownerToken = ref('');
const newToken = ref('');
const keepSnapshot = ref(false);
const busy = ref(false);
const record = ref(null);
const message = ref('');
const resultLabels = Object.freeze({ never: '尚未刷新', live: '最近一次刷新成功', failed: '最近一次刷新失败', rejected: '最近一次请求被拒绝' });
const isToken = (value) => typeof value === 'string' && /^[a-f0-9]{64}$/u.test(value);
const date = (seconds) => Number.isSafeInteger(seconds) && seconds >= 0 && seconds < 4102444800 ? new Date(seconds * 1000).toLocaleString() : '未知';
let controller;

watch(ownerToken, () => { record.value = null; }, { flush: 'sync' });
onBeforeUnmount(() => controller?.abort());

async function copy(value, label) {
  try {
    await copyText(value);
    message.value = `已复制${label}。`;
  } catch {
    message.value = `无法写入剪贴板，请检查权限后重新复制${label}。`;
  }
}

async function confirmAction(action) {
  const warning = action === 'rotate' ? '轮换后旧的访问链接立即失效，需要把新链接重新导入客户端。确定轮换？' : '撤销后此链接不能再拉取，操作不可撤销。确定撤销？';
  if (window.confirm(warning)) await manage(action);
}

async function manage(action) {
  if (busy.value) return;
  const current = ownerToken.value;
  const payload = action === 'create'
    ? { action, adminToken: adminToken.value, conversionUrl: props.conversionUrl, keepSnapshot: props.allowSnapshots && keepSnapshot.value }
    : { action, ownerToken: current };
  controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), 12_000);
  busy.value = true;
  message.value = '';
  try {
    const response = await fetch('/managed-api/links', {
      method: 'POST', credentials: 'omit', cache: 'no-store', redirect: 'error', referrerPolicy: 'no-referrer', signal: controller.signal,
      headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload),
    });
    if (!response.ok) {
      message.value = response.status === 404 ? '链接不存在、已过期或管理令牌无效。' : '未能完成操作，请核对令牌或托管订阅设置。';
      return;
    }
    const state = await response.json();
    if (action !== 'create' && ownerToken.value !== current) return;
    if (state?.revoked === true) {
      record.value = null;
      ownerToken.value = '';
      newToken.value = '';
      message.value = '链接已撤销。';
      return;
    }
    if (action === 'create') {
      if (!isToken(state?.ownerToken)) throw new Error('invalid result');
      ownerToken.value = state.ownerToken;
      newToken.value = state.ownerToken;
    }
    const link = new URL(state.url);
    if (link.protocol !== 'https:' || !/^\/managed\/[a-f0-9]{64}$/u.test(link.pathname) || link.search || link.hash || link.username || link.password) throw new Error('invalid result');
    record.value = { ...state, url: link.toString() };
    message.value = action === 'rotate' ? '链接已轮换，请复制新地址。' : '';
  } catch {
    message.value = '托管订阅操作未确认。可使用管理令牌重新查看状态。';
  } finally {
    if (action === 'create') { adminToken.value = ''; keepSnapshot.value = false; }
    clearTimeout(timer);
    busy.value = false;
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

.tool-drawer .drawer-section {
  display: grid;
  gap: 6px;
  justify-items: start;
  width: 100%;
  min-width: 0;
}

.tool-drawer label:not(.check) {
  color: var(--ink-2);
  font: 500 13px/1.35 var(--sans);
}

.tool-drawer input.input {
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

.tool-drawer input.input:focus,
.tool-drawer input.input:focus-visible {
  border-color: var(--focus);
  outline: 2px solid color-mix(in srgb, var(--focus) 28%, transparent);
  outline-offset: 0;
}

.tool-drawer .check {
  min-height: 44px;
  display: inline-flex;
  align-items: center;
  gap: 8px;
  padding: 0 6px;
  margin-inline-start: -6px;
  border-radius: 6px;
  cursor: pointer;
  color: var(--ink-2);
  font: 400 13.5px/1.35 var(--sans);
}

.tool-drawer .check input {
  width: 15px;
  height: 15px;
  margin: 0;
  flex: none;
  accent-color: var(--stamp);
}

.tool-drawer .check input:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: 2px;
}

.tool-drawer .drawer-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 16px;
}

.tool-drawer .drawer-record {
  display: grid;
  gap: 6px;
  justify-items: start;
  width: 100%;
  padding-top: 8px;
  border-top: 1px solid var(--rule);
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
