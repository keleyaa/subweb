<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import CopyFallback, { type CopyAttempt } from './CopyFallback.vue';
import { readServerError } from '../lib/serverError';
import { isStrictParam } from '../lib/diagnostics';
import type { HostedLinkState } from '../types';

export type HostedCopyKind = 'hosted-link' | 'hosted-token';

const props = defineProps<{
  conversionUrl: string;
  snapshotsEnabled: boolean;
  copied?: string;
  copyFallback?: CopyAttempt;
}>();

const emit = defineEmits<{
  copy: [text: string, kind: HostedCopyKind];
  resetCopy: [];
  busy: [value: boolean];
}>();

const open = ref(false);
const adminToken = ref('');
const ownerToken = ref('');
const keepSnapshot = ref(false);
const busy = ref(false);
const error = ref('');

async function hostedError(res: Response, fallback: string, owner = false, version = ownerVersion): Promise<void> {
  if (res.status === 400) fallback = '托管转换参数无效，请检查目标客户端、订阅链接和筛选正则。';
  if (res.status === 401) fallback = '管理令牌无效，请检查令牌。';
  if (res.status === 403) fallback = '服务拒绝了请求，请检查访问域名和订阅来源。';
  if (res.status === 404) fallback = owner ? '未找到该托管订阅或令牌无效。' : '未找到托管服务，请检查配置。';
  if (res.status === 409) fallback = '本站已达到 256 条有效托管订阅的上限。';
  if (res.status === 413) fallback = '托管转换参数超过本站后端的长度限制，请减少订阅地址或筛选内容。';
  const message = await readServerError(res, fallback, false, owner ? 'hosted-owner' : 'hosted');
  if (owner && version !== ownerVersion) return;
  if (owner && res.status === 404) state.value = null;
  error.value = message;
}

const state = ref<HostedLinkState | null>(null);
const status = computed(() => {
  switch (state.value?.lastResult) {
    case 'never': return { label: '尚未刷新', tone: '' };
    case 'live': return { label: '刷新成功', tone: 'ok' };
    case 'error':
    case 'failed': return { label: '刷新失败', tone: 'warn' };
    case 'rejected': return { label: '刷新被拒绝', tone: 'warn' };
    default: return { label: '状态未知', tone: '' };
  }
});
const expiry = computed(() => {
  const date = new Date((state.value?.expiresAt ?? 0) * 1000);
  if (!Number.isFinite(date.getTime()) || date.getTime() <= 0) return null;
  return { date, label: date.toLocaleDateString('zh-CN', { dateStyle: 'long' }) };
});
const daysLeft = ref(0);
watch([open, expiry], ([visible, end], _, onCleanup) => {
  if (!visible || !end) return;
  const expires = end.date.getTime();
  const day = 86_400_000;
  let timer: ReturnType<typeof setTimeout>;
  function update() {
    const remaining = expires - Date.now();
    daysLeft.value = Math.max(0, Math.ceil(remaining / day));
    if (remaining > 0) timer = setTimeout(update, remaining % day || day);
  }
  update();
  onCleanup(() => clearTimeout(timer));
});

let ownerVersion = 0;
watch(ownerToken, () => { ownerVersion++; state.value = null; }, { flush: 'sync' });
watch([open, () => state.value?.url], () => emit('resetCopy'));
watch(busy, (value) => emit('busy', value), { flush: 'sync' });

function onBeforeEnter(el: Element): void {
  (el as HTMLElement).style.height = '0px';
}
function onEnter(el: Element): void {
  const node = el as HTMLElement;
  void node.offsetHeight;
  node.style.height = `${node.scrollHeight}px`;
}
function onAfterEnter(el: Element): void {
  (el as HTMLElement).style.height = '';
}
function onBeforeLeave(el: Element): void {
  const node = el as HTMLElement;
  node.style.height = `${node.scrollHeight}px`;
}
function onLeave(el: Element): void {
  const node = el as HTMLElement;
  void node.offsetHeight;
  node.style.height = '0px';
}
function onAfterLeave(el: Element): void {
  (el as HTMLElement).style.height = '';
}

function extractQuery(rawUrl: string): string {
  try {
    const parsed = new URL(rawUrl);
    return parsed.search.replace(/^\?/u, '');
  } catch {
    return '';
  }
}

function managedRequest(body: { query?: string; ownerToken?: string; keepSnapshot?: boolean }) {
  // Both creation and rotation with a new query validate a full conversion.
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), body.query ? 90_000 : 30_000);
  return { body: JSON.stringify(body), signal: controller.signal, clear: () => clearTimeout(timer) };
}

async function createHosted(): Promise<void> {
  if (busy.value) return;
  const query = extractQuery(props.conversionUrl);
  if (!query) {
    error.value = '请先生成有效的转换链接。';
    return;
  }
  if (isStrictParam(new URLSearchParams(query).get('strict'))) {
    error.value = '托管订阅暂不支持严格 DNS 模式，请关闭严格保留 DNS 分流并重新生成链接。';
    return;
  }
  if (!adminToken.value.trim()) {
    error.value = '请输入托管管理令牌（MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN）。';
    return;
  }
  busy.value = true;
  error.value = '';
  const request = managedRequest({ query, keepSnapshot: props.snapshotsEnabled && keepSnapshot.value });
  try {
    const res = await fetch('/managed-api/links', {
      method: 'POST',
      signal: request.signal,
      headers: {
        'Content-Type': 'application/json',
        Authorization: `Bearer ${adminToken.value.trim()}`,
      },
      body: request.body,
    });
    if (!res.ok) {
      await hostedError(res, '创建托管订阅失败。');
      return;
    }
    const data = (await res.json()) as { ownerToken: string; url: string; expiresAt: number };
    ownerToken.value = data.ownerToken;
    state.value = {
      url: data.url,
      ownerToken: data.ownerToken,
      expiresAt: data.expiresAt,
      lastResult: 'never',
      keepSnapshot: props.snapshotsEnabled && keepSnapshot.value,
    };
  } catch {
    error.value = '连接中断，无法确认托管订阅是否创建成功。请检查网络与服务状态。';
  } finally {
    request.clear();
    busy.value = false;
  }
}

function copyOwnerToken(): void {
  const token = ownerToken.value.trim();
  if (token) emit('copy', token, 'hosted-token');
}

async function checkStatus(): Promise<void> {
  if (busy.value) return;
  if (!ownerToken.value.trim()) {
    error.value = '请输入 Owner Token 查询状态。';
    return;
  }
  const version = ownerVersion;
  const token = ownerToken.value.trim();
  busy.value = true;
  error.value = '';
  const request = managedRequest({ ownerToken: token });
  try {
    const res = await fetch('/managed-api/links/status', {
      method: 'POST',
      signal: request.signal,
      headers: { 'Content-Type': 'application/json' },
      body: request.body,
    });
    if (version !== ownerVersion) return;
    if (!res.ok) {
      await hostedError(res, '无法查询托管订阅状态。', true, version);
      return;
    }
    const result = (await res.json()) as HostedLinkState;
    if (version === ownerVersion) state.value = result;
  } catch {
    if (version === ownerVersion) error.value = '暂时无法查询托管订阅状态，请稍后重试。';
  } finally {
    request.clear();
    busy.value = false;
  }
}

async function rotateHosted(): Promise<void> {
  if (busy.value || !ownerToken.value.trim()) return;
  busy.value = true;
  error.value = '';
  const request = managedRequest({ ownerToken: ownerToken.value.trim() });
  try {
    const res = await fetch('/managed-api/links/rotate', {
      method: 'POST',
      signal: request.signal,
      headers: { 'Content-Type': 'application/json' },
      body: request.body,
    });
    if (!res.ok) {
      await hostedError(res, '轮换托管链接失败，请检查令牌和服务状态。', true);
      return;
    }
    state.value = (await res.json()) as HostedLinkState;
  } catch {
    state.value = null;
    error.value = '连接中断，无法确认链接是否已轮换。请查询状态获取当前链接。';
  } finally {
    request.clear();
    busy.value = false;
  }
}

async function revokeHosted(): Promise<void> {
  if (busy.value || !ownerToken.value.trim()) return;
  busy.value = true;
  error.value = '';
  const request = managedRequest({ ownerToken: ownerToken.value.trim() });
  try {
    const res = await fetch('/managed-api/links', {
      method: 'DELETE',
      signal: request.signal,
      headers: { 'Content-Type': 'application/json' },
      body: request.body,
    });
    if (!res.ok) {
      await hostedError(res, '撤销托管链接失败，请检查令牌和服务状态。', true);
      return;
    }
    state.value = null;
    ownerToken.value = '';
  } catch {
    state.value = null;
    error.value = '连接中断，无法确认链接是否已撤销。请查询状态确认。';
  } finally {
    request.clear();
    busy.value = false;
  }
}
</script>

<template>
  <div class="hosted">
    <button
      class="disclosure-trigger"
      type="button"
      :disabled="busy"
      :aria-expanded="open"
      @click="open = !open"
    >
      <span class="disclosure-left">
        <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <rect width="20" height="8" x="2" y="2" rx="2" ry="2" />
          <rect width="20" height="8" x="2" y="14" rx="2" ry="2" />
          <line x1="6" x2="6.01" y1="6" y2="6" />
          <line x1="6" x2="6.01" y1="18" y2="18" />
        </svg>
        托管订阅管理
      </span>
      <span class="disclosure-right">
        <span v-if="state" class="badge" :class="status.tone">{{ status.label }}</span>
        <svg class="chevron" :class="{ open }" width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <path d="m6 9 6 6 6-6" />
        </svg>
      </span>
    </button>

    <Transition
      name="accordion"
      @before-enter="onBeforeEnter"
      @enter="onEnter"
      @after-enter="onAfterEnter"
      @before-leave="onBeforeLeave"
      @leave="onLeave"
      @after-leave="onAfterLeave"
    >
      <div v-if="open">
        <div class="disclosure-body">
      <p class="hint" style="margin-top: 0">
        托管订阅由本站后端执行转换；即使转换链接使用自定义后端，托管时也仅提取其转换参数。
      </p>

      <div class="hosted-section">
        <p class="opt-group-title">新建托管链接</p>
        <div class="field">
          <label class="field-label" for="hosted-admin-token">管理令牌</label>
          <input
            id="hosted-admin-token"
            v-model="adminToken"
            :disabled="busy"
            type="password"
            autocomplete="off"
            aria-label="管理令牌"
            placeholder="MANAGED_SUBSCRIPTIONS_ADMIN_TOKEN"
          />
        </div>
        <label v-if="snapshotsEnabled" class="toggle-row">
          <span class="toggle-copy">
            保留最近可用快照
            <span class="toggle-sub">保存不超过 512 KiB 的转换结果，供上游失败时回退</span>
          </span>
          <span class="switch">
            <input v-model="keepSnapshot" type="checkbox" :disabled="busy" />
            <span class="switch-track" aria-hidden="true" />
          </span>
        </label>
        <div class="actions">
          <button class="btn" type="button" :disabled="busy || !conversionUrl" @click="createHosted">创建托管链接</button>
          <span v-if="!conversionUrl" class="hint">请先生成订阅链接。</span>
        </div>
      </div>

      <div class="hosted-section">
        <p class="opt-group-title">查询、轮换或撤销</p>
        <div class="field">
          <label class="field-label" for="hosted-owner-token">Owner Token</label>
          <input
            id="hosted-owner-token"
            v-model="ownerToken"
            :disabled="busy"
            type="password"
            autocomplete="off"
            aria-label="Owner Token"
            placeholder="输入创建时返回的 Owner Token"
          />
        </div>
        <div class="actions">
          <button class="btn" type="button" :disabled="busy" @click="checkStatus">查询状态</button>
          <button class="btn" type="button" :disabled="busy || !ownerToken.trim()" @click="rotateHosted">轮换链接</button>
          <button class="btn danger" type="button" :disabled="busy || !ownerToken.trim()" @click="revokeHosted">撤销托管</button>
        </div>
      </div>

      <p v-if="error" class="alert error" role="alert">
        <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <circle cx="12" cy="12" r="10" />
          <path d="M12 8v4" />
          <path d="M12 16h.01" />
        </svg>
        <span>{{ error }}</span>
      </p>

      <div v-if="state" class="hosted-state">
        <div class="pane-head" style="margin-bottom: 0">
          <span class="field-label">当前托管链接</span>
          <span class="badge" :class="status.tone">{{ status.label }}</span>
        </div>
        <code>{{ state.url }}</code>
        <p v-if="expiry" class="hint">
          <time :datetime="expiry.date.toISOString()">{{ expiry.label }}</time> 到期 ·
          {{ daysLeft > 0 ? `剩余 ${daysLeft} 天` : '已到期' }}
          <span v-if="daysLeft > 0 && daysLeft <= 14">。轮换可续期 90 天，旧链接随即失效。</span>
        </p>
        <p v-if="state.snapshotTooLarge" class="alert warn" role="status">
          最近一次成功结果超过 512 KiB，未更新快照。{{ state.snapshotAvailable ? '可回退至上次快照。' : '暂无可用快照。' }}
        </p>
        <p v-else-if="state.keepSnapshot && state.snapshotAvailable !== undefined" class="hint">
          {{ state.snapshotAvailable ? '已保存可用快照' : '暂无可用快照' }}
        </p>
        <div class="actions">
          <button class="btn" :class="{ copied: copied === 'hosted-link' }" type="button" @click="emit('copy', state.url, 'hosted-link')">
            {{ copied === 'hosted-link' ? '已复制托管链接' : '复制托管链接' }}
          </button>
          <button v-if="ownerToken.trim()" class="btn" :class="{ copied: copied === 'hosted-token' }" type="button" @click="copyOwnerToken">
            {{ copied === 'hosted-token' ? '已复制' : '复制' }} Owner Token（请妥善保存）
          </button>
        </div>
        <CopyFallback
          v-if="copyFallback"
          id="hosted-copy-fallback"
          :attempt="copyFallback"
          @hide="emit('resetCopy')"
        />
      </div>
        </div>
      </div>
    </Transition>
  </div>
</template>
