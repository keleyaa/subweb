<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';
import CopyFallback, { type CopyAttempt } from './components/CopyFallback.vue';
import HostedDrawer, { type HostedCopyKind } from './components/HostedDrawer.vue';
import QrModal from './components/QrModal.vue';
import SelectMenu, { type SelectOption } from './components/SelectMenu.vue';
import Turnstile from './components/Turnstile.vue';
import { loadRuntimeConfig } from './config';
import { installActionHints } from './lib/actionHints';
import { dnsStatusLabel, dnsStrictModeHint, isStrictParam, sourceFormatBadge } from './lib/diagnostics';
import { readServerError } from './lib/serverError';
import { canEncodeQr } from './lib/qrcode';
import { COMMON_TARGETS, EXTRA_TARGETS, TARGET_OPTIONS, buildClientDeepLink, findTargetOption, isShareListTarget, nextTargetIndex, ruleSetDisabledReason } from './lib/targets';
import { buildConversionUrl, exceedsQueryLimit, maskSensitiveUrl, nodeFilter, parseSubscriptionSources, resolveBackend, shortLinkIssue, summarizeSources, supportsBuiltinInspection } from './lib/url';
import type { AdvancedOptions, ConversionErrorField, DnsInspectionStatus, InspectionReport, ShortLinkResponse } from './types';

const cfg = loadRuntimeConfig();
const root = ref<HTMLElement | null>(null);
const rawUrls = ref('');
const target = ref('clash');
const showExtra = ref(false);
const showAdvanced = ref(false);
const customApi = ref(cfg.apiUrl);
const remoteConfig = ref('');
const customRemoteConfig = ref('');
const turnstileRef = ref<{ reset: () => void } | null>(null);
const opts = reactive<AdvancedOptions>({
  include: '', exclude: '', emoji: true, udp: null, scv: null, sort: false, list: false,
  preserve: true, strict: false, ruleSet: false, providerMode: false,
});

const errorMsg = ref('');
const errorField = ref<ConversionErrorField>();
const resultUrl = ref('');
const resultTarget = ref('');
const resultPulse = ref(false);
const resultInvalidated = ref(false);
const priorShortUrl = ref('');
type CopyKind = 'main' | 'short' | HostedCopyKind;
type CopyScope = 'result' | 'hosted';
const copied = reactive<Partial<Record<CopyScope, CopyKind>>>({});
const copyVersion: Record<CopyScope, number> = { result: 0, hosted: 0 };
const copyTimers: Partial<Record<CopyScope, ReturnType<typeof setTimeout>>> = {};
const copyFallback = reactive<Partial<Record<CopyScope, CopyAttempt>>>({});
const customApiInput = ref<HTMLInputElement | null>(null);
const shortcutHint = ref('⌘↵');
const canPaste = ref(false);
const showQr = ref(false);
const shortUrl = ref('');
const shortBusy = ref(false);
const turnstileToken = ref('');
const turnstileLoadFailed = ref(false);
const report = ref<InspectionReport | null>(null);
const inspecting = ref(false);
const managedBusy = ref(false);
let resultVersion = 0;
let inspectionVersion = 0;
let pulseTimer: ReturnType<typeof setTimeout> | undefined;
let inspectionController: AbortController | undefined;
let shortController: AbortController | undefined;
let discardShortResponse = false;

const sourceFeedback = computed(() => {
  const parsed = parseSubscriptionSources(rawUrls.value);
  if (!parsed.ok) return null;
  return { summary: summarizeSources(rawUrls.value), hasNonHttpsUrl: parsed.hasNonHttpsUrl };
});

const option = computed(() => findTargetOption(target.value));
const resultOption = computed(() => findTargetOption(resultTarget.value || target.value));
const visibleTargets = computed(() => showExtra.value
  ? TARGET_OPTIONS
  : [...COMMON_TARGETS, ...EXTRA_TARGETS.filter((item) => item.value === target.value)]);
const backendOptions = computed(() => ({
  apiUrl: customApi.value, defaultApiUrl: cfg.apiUrl, customBackendEnabled: cfg.customBackendEnabled,
}));
const backend = computed(() => resolveBackend(backendOptions.value));
const canInspect = computed(() => resultTarget.value === target.value && supportsBuiltinInspection(resultUrl.value, cfg.apiUrl));
const shortProblem = computed(() => shortLinkIssue(resultUrl.value, cfg.apiUrl, cfg.customBackendEnabled));
const includeHint = computed(() => filterHint(opts.include));
const excludeHint = computed(() => filterHint(opts.exclude));
const qrTooLong = computed(() => Boolean(resultUrl.value) && !canEncodeQr(shortUrl.value || resultUrl.value));
const deepLink = computed(() => (resultUrl.value ? buildClientDeepLink(resultTarget.value, resultUrl.value) : null));
const safeMenuItems = computed(() =>
  (cfg.menuItem ?? []).filter((m) => typeof m.link === 'string' && /^https:\/\//iu.test(m.link)),
);

const udpOptions: ReadonlyArray<{ value: boolean | null; label: string }> = [
  { value: null, label: '跟随上游' },
  { value: true, label: '强制开启' },
  { value: false, label: '强制关闭' },
];

const scvOptions: ReadonlyArray<{ value: boolean | null; label: string }> = [
  { value: null, label: '跟随上游' },
  { value: false, label: '严格校验' },
  { value: true, label: '跳过验证' },
];

const remoteConfigMenuOptions = computed<SelectOption[]>(() => [
  { value: '', label: '内置防泄漏规则' },
  ...cfg.remoteConfigOptions.map((p) => ({ value: p.value, label: p.text })),
  { value: '__custom__', label: '自定义远程 .ini 地址…', muted: true },
]);

const udpIndex = computed(() => Math.max(0, udpOptions.findIndex((o) => o.value === opts.udp)));
const scvIndex = computed(() => Math.max(0, scvOptions.findIndex((o) => o.value === opts.scv)));

function resetAdvanced(): void {
  opts.include = '';
  opts.exclude = '';
  opts.emoji = true;
  opts.udp = null;
  opts.scv = null;
  opts.sort = false;
  opts.list = false;
  opts.preserve = true;
  opts.strict = false;
  opts.ruleSet = false;
  opts.providerMode = false;
  remoteConfig.value = '';
  customRemoteConfig.value = '';
  if (cfg.customBackendEnabled) customApi.value = cfg.apiUrl;
}

async function pasteFromClipboard(): Promise<void> {
  try {
    const text = await navigator.clipboard.readText();
    if (!text) return;
    rawUrls.value = rawUrls.value.trim() ? `${rawUrls.value.trimEnd()}\n${text.trim()}` : text.trim();
  } catch {
    errorMsg.value = '无法读取剪贴板，请直接在输入框内按粘贴快捷键。';
  }
}

async function focusBackendInput(): Promise<void> {
  showAdvanced.value = true;
  await nextTick();
  customApiInput.value?.focus({ preventScroll: true });
  setTimeout(() => {
    customApiInput.value?.scrollIntoView({ behavior: 'smooth', block: 'center' });
  }, 180);
}

const ruleSetReason = computed(() => ruleSetDisabledReason(target.value, opts.list, remoteConfig.value));
watch(ruleSetReason, (reason) => {
  if (reason) opts.ruleSet = false;
});

const modifiedAdvancedCount = computed(() => {
  let count = 0;
  if (!opts.preserve) count++;
  if (opts.strict) count++;
  if (!opts.emoji) count++;
  if (opts.ruleSet) count++;
  if (opts.providerMode) count++;
  if (opts.sort) count++;
  if (opts.list) count++;
  if (nodeFilter(opts.include)) count++;
  if (nodeFilter(opts.exclude)) count++;
  if (opts.udp !== null) count++;
  if (opts.scv !== null) count++;
  if (remoteConfig.value !== '') count++;
  if (cfg.customBackendEnabled && customApi.value.trim() !== cfg.apiUrl.trim()) count++;
  return count;
});

const trafficPercent = computed(() => {
  const t = report.value?.traffic;
  if (!t || !Number.isFinite(t.totalBytes) || t.totalBytes <= 0) return 0;
  return Math.min(100, Math.max(0, Math.round((t.usedBytes / t.totalBytes) * 100)));
});

function dnsBadgeTone(status: DnsInspectionStatus): 'ok' | 'warn' | '' {
  if (status === 'preserved' || status === 'translated') return 'ok';
  if (status === 'default' || status === 'not_applicable') return '';
  return 'warn';
}

/* Smooth interruptible accordion height hooks */
function onAccordionBeforeEnter(el: Element): void {
  const node = el as HTMLElement;
  node.style.height = '0px';
}
function onAccordionEnter(el: Element): void {
  const node = el as HTMLElement;
  void node.offsetHeight;
  node.style.height = `${node.scrollHeight}px`;
}
function onAccordionAfterEnter(el: Element): void {
  (el as HTMLElement).style.height = '';
}
function onAccordionBeforeLeave(el: Element): void {
  const node = el as HTMLElement;
  node.style.height = `${node.scrollHeight}px`;
}
function onAccordionLeave(el: Element): void {
  const node = el as HTMLElement;
  void node.offsetHeight;
  node.style.height = '0px';
}
function onAccordionAfterLeave(el: Element): void {
  (el as HTMLElement).style.height = '';
}

function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B';
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
  let val = bytes;
  let idx = 0;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx++;
  }
  return `${val.toFixed(idx === 0 ? 0 : 2)} ${units[idx]}`;
}

const expiryDate = new Intl.DateTimeFormat('zh-CN', {
  timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit',
});

function formatExpiry(seconds: number): string {
  const date = new Date(seconds * 1000);
  if (!Number.isFinite(date.getTime()) || seconds <= 0) return '未知';
  const parts = expiryDate.formatToParts(date);
  return ['year', 'month', 'day'].map(type => parts.find(part => part.type === type)?.value).join('-');
}

function radioStep(e: KeyboardEvent): number {
  if (!(e.target instanceof HTMLElement) || e.target.getAttribute('role') !== 'radio') return 0;
  if (e.key === 'ArrowRight' || e.key === 'ArrowDown') return 1;
  if (e.key === 'ArrowLeft' || e.key === 'ArrowUp') return -1;
  return 0;
}

function onTargetKeydown(e: KeyboardEvent): void {
  const delta = radioStep(e);
  if (!delta) return;
  e.preventDefault();
  const visible = visibleTargets.value;
  const idx = visible.findIndex((t) => t.value === target.value);
  const next = visible[nextTargetIndex(idx, delta, visible.length)];
  if (next) {
    target.value = next.value;
    void nextTick(() => root.value?.querySelector<HTMLElement>('[role="radio"][aria-checked="true"]')?.focus());
  }
}

function onSegmentKeydown(e: KeyboardEvent, field: 'udp' | 'scv'): void {
  const group = e.currentTarget;
  const delta = radioStep(e);
  if (!delta || !(group instanceof HTMLElement)) return;
  e.preventDefault();
  const options = field === 'udp' ? udpOptions : scvOptions;
  const index = field === 'udp' ? udpIndex.value : scvIndex.value;
  opts[field] = options[nextTargetIndex(index, delta, options.length)].value;
  void nextTick(() => group.querySelector<HTMLElement>('[role="radio"][aria-checked="true"]')?.focus());
}

function clearResult(): void {
  resultVersion++;
  inspectionVersion++;
  inspectionController?.abort();
  inspecting.value = false;
  clearTimeout(pulseTimer);
  resultPulse.value = false;
  errorMsg.value = '';
  resetCopy('result');
  showQr.value = false;
  resultUrl.value = '';
  resultTarget.value = '';
  shortUrl.value = '';
  report.value = null;
}

// Invalidate synchronously so a keyboard shortcut in the same tick can
// generate a fresh result. Submitted writes finish independently.
watch([rawUrls, target, customApi, remoteConfig, customRemoteConfig, opts], () => {
  if (!rawUrls.value.trim()) {
    priorShortUrl.value = '';
    if (shortBusy.value) discardShortResponse = true;
  }
  errorMsg.value = '';
  errorField.value = undefined;
  if (!resultUrl.value) return;
  resultInvalidated.value = true;
  clearResult();
  turnstileToken.value = '';
  turnstileLoadFailed.value = false;
}, { deep: true, flush: 'sync' });

function filterHint(raw: string): string {
  const pattern = nodeFilter(raw);
  if (!pattern || pattern.length > 4096) return '';
  try {
    new RegExp(pattern, 'u');
    return '';
  } catch {
    return '浏览器无法解析这条正则表达式。仍可生成链接，以服务端校验为准。';
  }
}

function generate(): void {
  if (managedBusy.value || shortBusy.value) return;
  const alreadyVisible = Boolean(resultUrl.value);
  clearResult();
  resultInvalidated.value = false;
  priorShortUrl.value = '';
  const isManualRemote = remoteConfig.value === '__custom__';
  const built = buildConversionUrl({
    rawUrls: rawUrls.value, target: target.value, ...backendOptions.value,
    conversionMaxRequestBytes: cfg.conversionMaxRequestBytes,
    remoteConfig: isManualRemote ? customRemoteConfig.value : remoteConfig.value,
    isManualRemoteConfig: isManualRemote, include: opts.include, exclude: opts.exclude, emoji: opts.emoji,
    udp: opts.udp, scv: opts.scv, sort: opts.sort, list: opts.list, preserve: opts.preserve,
    strict: opts.strict, providerMode: opts.providerMode, ruleSet: opts.ruleSet,
  });
  errorField.value = built.ok ? undefined : built.field;
  if (!built.ok) {
    if (built.field !== 'url') showAdvanced.value = true;
    errorMsg.value = built.message;
    return;
  }
  resultUrl.value = built.url;
  resultTarget.value = target.value;
  if (alreadyVisible) {
    resultPulse.value = true;
    pulseTimer = setTimeout(() => { resultPulse.value = false; }, 380);
  }
}

function resetCopy(scope: CopyScope): void {
  copyVersion[scope]++;
  clearTimeout(copyTimers[scope]);
  copied[scope] = undefined;
  copyFallback[scope] = undefined;
}

async function copy(text: string, kind: CopyKind): Promise<void> {
  const scope = kind === 'main' || kind === 'short' ? 'result' : 'hosted';
  resetCopy(scope);
  const version = copyVersion[scope];
  try {
    await navigator.clipboard.writeText(text);
    if (copyVersion[scope] !== version) return;
    if (scope === 'result') errorMsg.value = '';
    copied[scope] = kind;
    copyTimers[scope] = setTimeout(() => resetCopy(scope), 1600);
  } catch {
    if (copyVersion[scope] !== version) return;
    copyFallback[scope] = { text };
  }
}

async function inspect(): Promise<void> {
  if (!canInspect.value || inspecting.value) return;
  const url = new URL(`${resultUrl.value}&inspect=1`);
  const maxRequestBytes = cfg.conversionMaxRequestBytes;
  if (exceedsQueryLimit(url, maxRequestBytes)) {
    report.value = null;
    errorMsg.value = `诊断参数超过内置后端的 ${maxRequestBytes} 字节限制，请减少订阅地址或筛选内容后重新生成。`;
    return;
  }
  const version = ++inspectionVersion;
  const controller = new AbortController();
  inspectionController = controller;
  // The built-in conversion deadline can be configured up to 65 seconds.
  const timeout = setTimeout(() => controller.abort(), 90_000);
  inspecting.value = true;
  errorMsg.value = '';
  report.value = null;
  try {
    const route = import.meta.env.DEV ? `${url.pathname}${url.search}` : url.href;
    const res = await fetch(route, { signal: controller.signal });
    if (!res.ok) {
      const message = await readServerError(res, '诊断失败', isStrictParam(url.searchParams.get('strict')));
      if (version === inspectionVersion) errorMsg.value = message;
      return;
    }
    const data = (await res.json()) as InspectionReport;
    if (version === inspectionVersion) report.value = data;
  } catch {
    if (version === inspectionVersion) {
      errorMsg.value = controller.signal.aborted
        ? '诊断超时，请检查网络和后端状态后重试。'
        : '诊断失败：后端不可达或订阅无法解析。';
    }
  } finally {
    clearTimeout(timeout);
    if (version === inspectionVersion) inspecting.value = false;
  }
}

async function makeShort(): Promise<void> {
  if (!resultUrl.value || shortBusy.value || shortProblem.value) return;
  if (cfg.turnstileSiteKey && !turnstileToken.value) {
    errorMsg.value = turnstileLoadFailed.value ? '人机验证加载失败，请重新加载验证。' : '请先完成人机验证。';
    return;
  }
  const body = JSON.stringify({ url: resultUrl.value, turnstileToken: turnstileToken.value });
  if (new TextEncoder().encode(body).length > 16 * 1024) {
    errorMsg.value = '短链请求过长，请减少订阅地址或筛选内容后重试。';
    return;
  }
  const version = resultVersion;
  const strict = isStrictParam(new URL(resultUrl.value).searchParams.get('strict'));
  const controller = new AbortController();
  shortController = controller;
  discardShortResponse = false;
  const timeout = setTimeout(() => controller.abort(), 30_000);
  shortBusy.value = true;
  errorMsg.value = '';
  try {
    const res = await fetch('/short-api/links', {
      method: 'POST',
      signal: controller.signal,
      headers: { 'Content-Type': 'application/json' },
      body,
    });
    if (!res.ok) {
      const message = await readServerError(res, '短链生成失败', strict, 'short-link');
      if (shortController === controller && !discardShortResponse) {
        errorMsg.value = version === resultVersion ? message : '修改前提交的短链生成失败。';
      }
      return;
    }
    const data = (await res.json()) as ShortLinkResponse;
    if (version === resultVersion) shortUrl.value = data.shortUrl;
    else if (shortController === controller && !discardShortResponse) priorShortUrl.value = data.shortUrl;
  } catch {
    if (shortController === controller && !discardShortResponse) errorMsg.value = '连接中断，无法确认短链是否创建成功。请检查网络与服务状态。';
  } finally {
    clearTimeout(timeout);
    if (shortController === controller) {
      shortController = undefined;
      shortBusy.value = false;
      turnstileToken.value = '';
      turnstileRef.value?.reset();
    }
  }
}

let disposeHints: (() => void) | undefined;
onMounted(() => {
  if (typeof navigator !== 'undefined') {
    const isApple = /Mac|iPhone|iPad|iPod/i.test(navigator.platform || navigator.userAgent || '');
    shortcutHint.value = isApple ? '⌘↵' : 'Ctrl↵';
    canPaste.value = typeof navigator.clipboard?.readText === 'function';
  }
  if (root.value) disposeHints = installActionHints(root.value);
});
onBeforeUnmount(() => {
  resultVersion++;
  inspectionVersion++;
  resetCopy('result');
  resetCopy('hosted');
  clearTimeout(pulseTimer);
  inspectionController?.abort();
  shortController?.abort();
  shortController = undefined;
  disposeHints?.();
});
</script>

<template>
  <main ref="root" class="studio">
    <header class="topbar">
      <div class="brand">
        <div class="brand-mark" aria-hidden="true">
          <svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.1" stroke-linecap="round" stroke-linejoin="round">
            <path d="M5 7l6 5-6 5" />
            <path d="M13 8h4a4 4 0 0 1 0 8h-4" />
            <path d="M12 12h7" />
          </svg>
        </div>
        <div class="brand-copy">
          <h1 class="brand-title">Subweb Converter 订阅转换</h1>
          <p class="brand-sub">支持 Clash / Mihomo、Sing-box、Surge、Shadowrocket 等多客户端格式互转</p>
        </div>
      </div>

      <div class="topbar-actions">
        <span class="privacy-pill" title="转换链接在浏览器本地构建">
          <span class="privacy-dot" aria-hidden="true" />
          本地构建
        </span>
      </div>
    </header>

    <section class="sheet" aria-label="订阅转换配置">
      <!-- 01 Source -->
      <div class="pane">
        <div class="pane-head">
          <label class="pane-title" for="src">
            <span class="step-num">01</span>
            订阅链接或节点 URI
          </label>
          <div class="pane-meta">
            <Transition name="panel">
              <span v-if="sourceFeedback" id="source-feedback" class="badge" :class="sourceFeedback.hasNonHttpsUrl ? 'warn' : 'ok'">
                {{ sourceFeedback.summary }}<template v-if="sourceFeedback.hasNonHttpsUrl"> · 含 HTTP</template>
              </span>
            </Transition>
            <button v-if="canPaste" type="button" class="text-btn" @click="pasteFromClipboard">粘贴</button>
            <button v-if="rawUrls.trim()" type="button" class="text-btn" @click="rawUrls = ''">清空</button>
          </div>
        </div>
        <textarea
          id="src"
          v-model="rawUrls"
          rows="4"
          spellcheck="false"
          :aria-invalid="errorField === 'url' || undefined"
          :aria-describedby="errorField === 'url' ? 'conversion-error' : sourceFeedback ? 'source-feedback' : undefined"
          placeholder="粘贴订阅链接或节点 URI，多个源用换行或 | 分隔&#10;例如：https://example.com/sub?token=…"
          @keydown.meta.enter.prevent="generate"
          @keydown.ctrl.enter.prevent="generate"
        />
      </div>

      <!-- 02 Target Client -->
      <div class="pane">
        <div class="pane-head">
          <div class="pane-title">
            <span class="step-num">02</span>
            目标客户端
          </div>
          <button type="button" class="text-btn" :aria-expanded="showExtra" @click="showExtra = !showExtra">
            <span>{{ showExtra ? '收起更多客户端' : `全部 ${TARGET_OPTIONS.length} 个客户端` }}</span>
            <svg class="chevron" :class="{ open: showExtra }" width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="m6 9 6 6 6-6" />
            </svg>
          </button>
        </div>

        <div class="client-grid" role="radiogroup" aria-label="目标客户端" @keydown="onTargetKeydown"
             :aria-invalid="errorField === 'target' || undefined"
             :aria-describedby="errorField === 'target' ? 'conversion-error' : undefined">
          <button
            v-for="t in visibleTargets"
            :key="t.value"
            type="button"
            role="radio"
            class="client-tile"
            :class="{ on: target === t.value }"
            :aria-checked="target === t.value"
            :tabindex="target === t.value ? 0 : -1"
            :style="{ '--tile-dot': t.accent }"
            @click="target = t.value"
          >
            <span class="client-dot" aria-hidden="true" />
            <span class="client-name">{{ t.label }}</span>
            <svg class="client-check" width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="M20 6 9 17l-5-5" />
            </svg>
          </button>
        </div>

        <div class="client-note">
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <circle cx="12" cy="12" r="10" />
            <path d="M12 16v-4" />
            <path d="M12 8h.01" />
          </svg>
          <Transition name="hint-swap" mode="out-in">
            <span :key="option.value">{{ option.importHint }}</span>
          </Transition>
        </div>
      </div>

      <!-- 03 Advanced Options -->
      <div class="pane" style="padding: 0">
        <button
          class="disclosure-trigger"
          type="button"
          :aria-expanded="showAdvanced"
          @click="showAdvanced = !showAdvanced"
        >
          <span class="disclosure-left">
            <span class="step-num">03</span>
            高级参数
          </span>
          <span class="disclosure-right">
            <span v-if="modifiedAdvancedCount > 0" class="badge accent">已调整 {{ modifiedAdvancedCount }} 项</span>
            <span v-else class="badge">默认配置</span>
            <svg class="chevron" :class="{ open: showAdvanced }" width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="m6 9 6 6 6-6" />
            </svg>
          </span>
        </button>

        <Transition
          name="accordion"
          @before-enter="onAccordionBeforeEnter"
          @enter="onAccordionEnter"
          @after-enter="onAccordionAfterEnter"
          @before-leave="onAccordionBeforeLeave"
          @leave="onAccordionLeave"
          @after-leave="onAccordionAfterLeave"
        >
          <div v-show="showAdvanced">
            <div class="disclosure-body">
              <div class="opt-group">
                <div class="pane-head" style="margin-bottom: 0">
                  <p class="opt-group-title">转换与协议策略</p>
                  <button v-if="modifiedAdvancedCount > 0" type="button" class="text-btn" @click="resetAdvanced">恢复默认</button>
                </div>
                <div class="toggle-grid">
                  <label class="toggle-row">
                    <span class="toggle-copy">
                      保留机场私有 DNS / ECH
                      <span class="toggle-sub">默认推荐，跨客户端翻译 DNS</span>
                    </span>
                    <span class="switch">
                      <input v-model="opts.preserve" type="checkbox" />
                      <span class="switch-track" aria-hidden="true" />
                    </span>
                  </label>

                  <label class="toggle-row">
                    <span class="toggle-copy">
                      严格保留 DNS 分流
                      <span class="toggle-sub">不兼容时直接报错（strict=1）</span>
                    </span>
                    <span class="switch">
                      <input v-model="opts.strict" type="checkbox" />
                      <span class="switch-track" aria-hidden="true" />
                    </span>
                  </label>

                  <label class="toggle-row">
                    <span class="toggle-copy">
                      精简规则集
                      <span class="toggle-sub">{{ ruleSetReason || 'Mihomo 使用 .mrs，sing-box 使用 .srs，Stash 使用 YAML 规则提供者' }}</span>
                    </span>
                    <span class="switch">
                      <input v-model="opts.ruleSet" type="checkbox" :disabled="!!ruleSetReason" />
                      <span class="switch-track" aria-hidden="true" />
                    </span>
                  </label>

                  <label class="toggle-row">
                    <span class="toggle-copy">
                      客户端直连拉取
                      <span class="toggle-sub">机场封禁云主机 IP 时使用</span>
                    </span>
                    <span class="switch">
                      <input id="opt-provider" v-model="opts.providerMode" type="checkbox"
                             :aria-invalid="errorField === 'provider' || undefined"
                             :aria-describedby="errorField === 'provider' ? 'conversion-error' : undefined" />
                      <span class="switch-track" aria-hidden="true" />
                    </span>
                  </label>
                </div>

                <div class="toggle-grid-3">
                  <label class="toggle-row">
                    <span class="toggle-copy">节点旗帜 Emoji</span>
                    <span class="switch">
                      <input v-model="opts.emoji" type="checkbox" />
                      <span class="switch-track" aria-hidden="true" />
                    </span>
                  </label>

                  <label class="toggle-row">
                    <span class="toggle-copy">节点排序</span>
                    <span class="switch">
                      <input v-model="opts.sort" type="checkbox" />
                      <span class="switch-track" aria-hidden="true" />
                    </span>
                  </label>

                  <label class="toggle-row">
                    <span class="toggle-copy">仅输出节点列表</span>
                    <span class="switch">
                      <input v-model="opts.list" type="checkbox" />
                      <span class="switch-track" aria-hidden="true" />
                    </span>
                  </label>
                </div>
              </div>

              <div class="opt-group">
                <p class="opt-group-title">节点筛选（正则表达式）</p>
                <div class="grid2">
                  <div class="field">
                    <label class="field-label" for="opt-include">包含节点</label>
                    <input
                      id="opt-include"
                      v-model="opts.include"
                      :aria-invalid="errorField === 'include' || undefined"
                      :aria-describedby="errorField === 'include' ? 'conversion-error' : includeHint ? 'opt-include-hint' : undefined"
                      aria-label="包含节点正则表达式"
                      placeholder="例如 (?!过期).*"
                      spellcheck="false"
                    />
                    <p v-if="includeHint" id="opt-include-hint" class="hint" role="status">{{ includeHint }}</p>
                  </div>
                  <div class="field">
                    <label class="field-label" for="opt-exclude">排除节点</label>
                    <input
                      id="opt-exclude"
                      v-model="opts.exclude"
                      :aria-invalid="errorField === 'exclude' || undefined"
                      :aria-describedby="errorField === 'exclude' ? 'conversion-error' : excludeHint ? 'opt-exclude-hint' : undefined"
                      aria-label="排除节点正则表达式"
                      placeholder="例如 官网|剩余流量"
                      spellcheck="false"
                    />
                    <p v-if="excludeHint" id="opt-exclude-hint" class="hint" role="status">{{ excludeHint }}</p>
                  </div>
                </div>
              </div>

              <div class="opt-group">
                <p class="opt-group-title">网络、规则与后端</p>
                <div class="grid2">
                  <div class="field">
                    <span class="field-label">UDP 转发</span>
                    <div class="segmented" role="radiogroup" aria-label="UDP 转发" @keydown="onSegmentKeydown($event, 'udp')">
                      <span class="seg-thumb" :style="{ transform: `translateX(${udpIndex * 100}%)` }" aria-hidden="true" />
                      <button
                        v-for="item in udpOptions"
                        :key="String(item.value)"
                        type="button"
                        role="radio"
                        class="seg-btn"
                        :class="{ on: opts.udp === item.value }"
                        :aria-checked="opts.udp === item.value"
                        :tabindex="opts.udp === item.value ? 0 : -1"
                        @click="opts.udp = item.value"
                      >
                        {{ item.label }}
                      </button>
                    </div>
                  </div>
                  <div class="field">
                    <span class="field-label">证书校验</span>
                    <div class="segmented" role="radiogroup" aria-label="证书校验" @keydown="onSegmentKeydown($event, 'scv')">
                      <span
                        class="seg-thumb"
                        :class="{ warn: opts.scv === true }"
                        :style="{ transform: `translateX(${scvIndex * 100}%)` }"
                        aria-hidden="true"
                      />
                      <button
                        v-for="item in scvOptions"
                        :key="String(item.value)"
                        type="button"
                        role="radio"
                        class="seg-btn"
                        :class="{ on: opts.scv === item.value, warn: item.value === true && opts.scv === true }"
                        :aria-checked="opts.scv === item.value"
                        :tabindex="opts.scv === item.value ? 0 : -1"
                        @click="opts.scv = item.value"
                      >
                        {{ item.label }}
                      </button>
                    </div>
                  </div>
                </div>

                <div class="field">
                  <label class="field-label" for="opt-remote">分流规则集</label>
                  <SelectMenu
                    id="opt-remote"
                    v-model="remoteConfig"
                    :options="remoteConfigMenuOptions"
                    aria-label="分流规则集"
                  />
                  <p v-if="remoteConfig && isShareListTarget(target) && backend.cleanApi" class="hint">
                    <template v-if="backend.usesDefaultApi">内置后端会下载并检查所选规则，检查失败会中止转换。分享链接只包含节点。</template>
                    <template v-else>转换请求会把规则地址发给自定义后端，由该后端决定是否下载和检查规则。</template>
                  </p>
                </div>

                <div v-if="remoteConfig === '__custom__'" class="field">
                  <label class="field-label" for="opt-remote-custom">自定义远程 .ini 地址</label>
                  <input
                    id="opt-remote-custom"
                    :aria-invalid="errorField === 'config' || undefined"
                    :aria-describedby="errorField === 'config' ? 'conversion-error' : undefined"
                    v-model="customRemoteConfig"
                    placeholder="https://raw.githubusercontent.com/.../config.ini"
                    spellcheck="false"
                  />
                </div>

            <div v-if="cfg.customBackendEnabled" class="field">
              <label class="field-label" for="opt-api">转换后端地址</label>
              <input
                id="opt-api"
                :aria-invalid="errorField === 'api' || undefined"
                :aria-describedby="errorField === 'api' ? 'conversion-error' : undefined"
                ref="customApiInput"
                v-model="customApi"
                aria-label="自定义转换后端地址"
                placeholder="https://api.example.com"
                spellcheck="false"
              />
            </div>
              </div>
            </div>
          </div>
        </Transition>
      </div>

      <!-- Action Footer -->
      <div class="action-footer">
        <div v-if="resultInvalidated" class="hint" role="status">
          输入或参数已更改，请重新生成订阅链接。
          <span v-if="shortBusy">正在处理修改前的短链请求。</span>
          <span v-else-if="priorShortUrl">修改前提交的短链已生成，仅对应之前的设置。<code>{{ priorShortUrl }}</code></span>
        </div>
        <Transition name="panel">
          <div v-if="!cfg.apiUrl && !customApi" class="alert warn">
            <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3Z" />
              <path d="M12 9v4" />
              <path d="M12 17h.01" />
            </svg>
            <span>后端尚未配置，请在高级参数中填写自定义后端地址。</span>
            <button v-if="cfg.customBackendEnabled" type="button" class="alert-action" @click="focusBackendInput">前往填写</button>
          </div>
        </Transition>

        <Transition name="panel">
          <p v-if="errorMsg" id="conversion-error" class="alert error" role="alert">
            <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <circle cx="12" cy="12" r="10" />
              <path d="M12 8v4" />
              <path d="M12 16h.01" />
            </svg>
            <span>{{ errorMsg }}</span>
          </p>
        </Transition>

        <Transition name="panel">
          <CopyFallback
            v-if="copyFallback.result"
            id="copy-fallback"
            :attempt="copyFallback.result"
            @hide="resetCopy('result')"
          />
        </Transition>

        <button
          class="btn primary"
          type="button"
          :disabled="managedBusy || shortBusy"
          data-hint="在本地构建转换链接，不会上传你的订阅"
          @click="generate"
        >
          <span>生成订阅链接</span>
          <kbd class="kbd" aria-hidden="true">{{ shortcutHint }}</kbd>
          <svg class="btn-arrow" width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.1" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="M5 12h14" />
            <path d="m12 5 7 7-7 7" />
          </svg>
        </button>
        <p class="footer-note">链接完全在浏览器本地拼接并脱敏显示，使用内置后端时可进行 X 光诊断</p>
      </div>
    </section>

    <!-- Conversion Output -->
    <Transition name="panel">
      <section v-show="resultUrl" class="sheet result-sheet" aria-live="polite" aria-label="转换结果">
        <div v-if="resultUrl" class="pane">
          <div class="pane-head">
            <div class="pane-title">
              <span class="result-dot" aria-hidden="true" />
              转换结果
            </div>
            <div class="pane-meta">
              <span class="badge">{{ resultOption.label }}</span>
              <span class="badge">已脱敏预览</span>
            </div>
          </div>

          <code class="result-code" :class="{ pulse: resultPulse }">{{ maskSensitiveUrl(resultUrl) }}</code>

          <div class="actions">
            <button class="btn accent-btn" :class="{ copied: copied.result === 'main' }" type="button" @click="copy(resultUrl, 'main')">
              <Transition name="swap" mode="out-in">
                <span v-if="copied.result === 'main'" key="copied" class="btn-swap">
                  <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                    <path d="M20 6 9 17l-5-5" />
                  </svg>
                  已复制
                </span>
                <span v-else key="copy" class="btn-swap">
                  <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                    <rect width="14" height="14" x="8" y="8" rx="2" ry="2" />
                    <path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2" />
                  </svg>
                  复制链接
                </span>
              </Transition>
            </button>

            <a v-if="deepLink" class="btn deeplink" :href="deepLink.href">
              <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <path d="M15 3h6v6" />
                <path d="M10 14 21 3" />
                <path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6" />
              </svg>
              {{ deepLink.label }}
            </a>

            <button class="btn" type="button" :disabled="qrTooLong" @click="showQr = true">
              <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <rect width="5" height="5" x="3" y="3" rx="1" />
                <rect width="5" height="5" x="16" y="3" rx="1" />
                <rect width="5" height="5" x="3" y="16" rx="1" />
                <path d="M21 16h-3a2 2 0 0 0-2 2v3" />
                <path d="M21 21v.01" />
                <path d="M12 7v3a2 2 0 0 1-2 2H7" />
                <path d="M3 12h.01" />
                <path d="M12 3h.01" />
                <path d="M12 16v.01" />
                <path d="M16 12h1" />
                <path d="M21 12v.01" />
                <path d="M12 21v-1" />
              </svg>
              二维码
            </button>

            <button v-if="canInspect" class="btn" type="button" :disabled="inspecting" @click="inspect">
              <svg v-if="inspecting" class="spin" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true">
                <path d="M21 12a9 9 0 1 1-6.219-8.56" />
              </svg>
              <svg v-else width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <path d="M22 12h-2.48a2 2 0 0 0-1.93 1.46l-2.35 8.36a.25.25 0 0 1-.48 0L9.24 2.18a.25.25 0 0 0-.48 0l-2.35 8.36A2 2 0 0 1 4.49 12H2" />
              </svg>
              {{ inspecting ? '诊断中…' : 'X 光诊断' }}
            </button>

            <button v-if="cfg.shortLinksEnabled" class="btn" type="button" :disabled="shortBusy || !!shortProblem"
              :aria-describedby="shortProblem ? 'short-https-hint' : undefined" @click="makeShort">
              <svg v-if="shortBusy" class="spin" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true">
                <path d="M21 12a9 9 0 1 1-6.219-8.56" />
              </svg>
              <svg v-else width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71" />
                <path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71" />
              </svg>
              {{ shortBusy ? '生成中…' : '生成短链' }}
            </button>
          </div>

          <p v-if="cfg.shortLinksEnabled && shortProblem" id="short-https-hint" class="hint" role="status">
            {{ shortProblem }}
          </p>
          <p v-if="qrTooLong" class="hint" role="status">
            {{ cfg.shortLinksEnabled && !shortProblem ? '链接过长，请先生成短链再使用二维码。' : '链接过长，请减少订阅地址或筛选条件后重新生成。' }}
          </p>

          <Turnstile
            v-if="resultUrl && cfg.shortLinksEnabled && !shortProblem && cfg.turnstileSiteKey"
            ref="turnstileRef"
            :site-key="cfg.turnstileSiteKey"
            @token="turnstileToken = $event"
            @load-failed="turnstileLoadFailed = $event"
          />

          <Transition name="panel">
            <div v-if="shortUrl" class="short-row">
              <code>{{ shortUrl }}</code>
              <button class="btn" :class="{ copied: copied.result === 'short' }" type="button" @click="copy(shortUrl, 'short')">
                <Transition name="swap" mode="out-in">
                  <span v-if="copied.result === 'short'" key="copied-s" class="btn-swap">
                    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                      <path d="M20 6 9 17l-5-5" />
                    </svg>
                    已复制
                  </span>
                  <span v-else key="copy-s" class="btn-swap">复制短链</span>
                </Transition>
              </button>
            </div>
          </Transition>
        </div>
      </section>
    </Transition>

    <!-- X-Ray Diagnostics Report -->
    <Transition name="panel">
      <section v-if="report" class="sheet" aria-label="X 光诊断报告">
        <div class="pane">
          <div class="pane-head">
            <div class="pane-title">X 光诊断报告</div>
            <span class="badge">{{ sourceFormatBadge(report.sourceFormat, report.providerMode) }}</span>
          </div>

          <div class="kpi-grid">
            <div class="kpi-cell">
              <span class="kpi-label">输出节点</span>
              <span class="kpi-value">{{ report.inputNodes }} → {{ report.outputNodes }}</span>
            </div>
            <div class="kpi-cell">
              <span class="kpi-label">ECH 节点</span>
              <span class="kpi-value">{{ report.echInputNodes }} → {{ report.echOutputNodes }}</span>
            </div>
            <div class="kpi-cell">
              <span class="kpi-label">DNS 状态</span>
              <span class="kpi-value text">
                <span class="badge" :class="dnsBadgeTone(report.dnsStatus)">{{ dnsStatusLabel(report.dnsStatus) }}</span>
              </span>
            </div>
          </div>

          <p v-if="dnsStrictModeHint(report.dnsStatus)" class="hint">{{ dnsStrictModeHint(report.dnsStatus) }}</p>

          <div v-if="report.traffic" class="traffic-bar-wrap">
            <div class="traffic-meta">
              <span class="field-label">
                套餐流量：{{ formatBytes(report.traffic.usedBytes) }} / {{ formatBytes(report.traffic.totalBytes) }}
              </span>
              <span v-if="report.traffic.expireUnix" class="muted">
                到期 {{ formatExpiry(report.traffic.expireUnix) }}
              </span>
            </div>
            <div class="traffic-track" role="progressbar" aria-label="套餐已用流量百分比" :aria-valuenow="trafficPercent" aria-valuemin="0" aria-valuemax="100">
              <div class="traffic-fill" :style="{ width: `${trafficPercent}%` }" />
            </div>
          </div>

          <div v-if="Object.keys(report.protocolCounts ?? {}).length" class="proto-list">
            <span v-for="(n, k) in report.protocolCounts" :key="k" class="proto-chip">
              {{ k }} <strong>{{ n }}</strong>
            </span>
          </div>

          <ul v-if="(report.warnings?.length ?? 0) + (report.filteredNodes?.length ?? 0) > 0" class="diag-log">
            <li v-for="(w, index) in report.warnings ?? []" :key="`w-${index}`" class="warn-item">{{ w }}</li>
            <li v-for="(f, index) in report.filteredNodes ?? []" :key="`f-${index}`">
              已过滤 {{ f.name }}（{{ f.reason }}）
            </li>
          </ul>
        </div>
      </section>
    </Transition>

    <!-- Hosted Managed Subscriptions -->
    <section v-if="cfg.managedLinksEnabled" class="sheet">
      <HostedDrawer
        :conversion-url="resultUrl"
        :snapshots-enabled="cfg.managedSnapshotsEnabled"
        :copied="copied.hosted"
        :copy-fallback="copyFallback.hosted"
        @copy="copy"
        @reset-copy="resetCopy('hosted')"
        @busy="managedBusy = $event"
      />
    </section>

    <Transition name="modal">
      <QrModal v-if="showQr" :text="shortUrl || resultUrl" @close="showQr = false" />
    </Transition>

    <footer class="foot">
      <span>Subweb Converter · 自托管订阅转换</span>
      <a v-for="(m, index) in safeMenuItems" :key="`${index}-${m.link}`" :href="m.link" target="_blank" rel="noopener noreferrer">{{ m.title }}</a>
    </footer>
  </main>
</template>
