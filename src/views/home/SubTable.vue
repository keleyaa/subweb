<template>
  <form
    class="studio-shell"
    :data-editing="Boolean(activeEditor)"
    :data-instant="instantAction"
    :style="{ '--client-accent': targetAccent }"
    @submit.prevent="handleSubscriptionAction"
  >
    <section class="studio-card" aria-labelledby="conversion-title">
      <div class="card-section">
        <div class="section-head">
          <h1 id="conversion-title" class="card-heading">订阅转换</h1>
          <span class="section-hint">每行一条，自动用 <code>|</code> 合并</span>
        </div>

        <label class="visually-hidden" for="subscription-urls">订阅链接</label>
        <textarea
          id="subscription-urls"
          v-model="urls"
          class="input url-textarea"
          data-hint="粘贴订阅地址；多条可合并。"
          rows="3"
          spellcheck="false"
          :placeholder="placeholder"
          :aria-invalid="invalidField === 'url' ? 'true' : undefined"
        ></textarea>

        <div class="input-meta">
          <span class="meta-summary">{{ urlsLabel }}</span>
          <label class="check-compact" data-hint="切换预览链接的脱敏显示，不改变复制内容。">
            <input v-model="showToken" type="checkbox" />
            <span>在预览中显示完整 token</span>
          </label>
        </div>

        <p v-if="inlineError && invalidField === 'url'" class="error" role="alert">{{ inlineError }}</p>
      </div>

      <div class="card-section">
        <div class="section-head">
          <span class="section-title">客户端格式</span>
          <button
            type="button"
            class="inline-toggle"
            data-edit="target-extra"
            data-hint="展开或收起其余兼容客户端格式。"
            :aria-expanded="showExtraTargets"
            @click="showExtraTargets = !showExtraTargets"
          >
            {{ extraTargetsToggleLabel }}
          </button>
        </div>

        <div class="opts" role="radiogroup" aria-label="客户端格式">
          <div class="opts-common">
            <label
              v-for="option in commonTargets"
              :key="option.value"
              class="opt"
              data-hint="将此格式用于转换链接。"
              :style="{ '--opt-accent': option.accent }"
            >
              <input
                type="radio"
                name="client"
                :value="option.value"
                :checked="target === option.value"
                @change="selectTarget(option.value)"
              />
              <span>{{ option.text }}</span>
            </label>
            <label
              v-if="!showExtraTargets && isExtraTargetSelected"
              :key="targetOption.value"
              class="opt"
              data-hint="将此格式用于转换链接。"
              :style="{ '--opt-accent': targetOption.accent }"
            >
              <input
                type="radio"
                name="client"
                :value="targetOption.value"
                checked
                @change="selectTarget(targetOption.value)"
              />
              <span>{{ targetOption.text }}</span>
            </label>
          </div>

          <div v-if="showExtraTargets" class="opts-extra">
            <label
              v-for="option in extraTargets"
              :key="option.value"
              class="opt"
              data-hint="将此格式用于转换链接。"
              :style="{ '--opt-accent': option.accent }"
            >
              <input
                type="radio"
                name="client"
                :value="option.value"
                :checked="target === option.value"
                @change="selectTarget(option.value)"
              />
              <span>{{ option.text }}</span>
            </label>
          </div>
        </div>
      </div>

      <div class="card-section">
        <div class="param-grid">
          <button
            type="button"
            class="param-trigger"
            data-edit="config"
            data-hint="选择预设规则，或填入自己的规则地址。"
            aria-controls="editor"
            :aria-expanded="activeEditor === 'config'"
            :data-set="Boolean(remoteConfig)"
            :data-invalid="invalidField === 'config'"
            @click="openEditor('config', $event)"
          >
            <span class="param-label">分流规则</span>
            <span class="param-value">{{ remoteLabel }}</span>
          </button>

          <button
            type="button"
            class="param-trigger"
            data-edit="more"
            data-hint="调整节点筛选、排序和协议选项。"
            aria-controls="editor"
            :aria-expanded="activeEditor === 'more'"
            :data-set="hasAppliedMoreConfig"
            @click="openEditor('more', $event)"
          >
            <span class="param-label">筛选与协议</span>
            <span class="param-value">{{ moreSummary }}</span>
          </button>

          <button
            v-if="customBackendEnabled"
            type="button"
            class="param-trigger"
            data-edit="api"
            data-hint="选择用来生成订阅的转换后端。"
            aria-controls="editor"
            :aria-expanded="activeEditor === 'api'"
            :data-set="isCustomApi"
            :data-invalid="invalidField === 'api'"
            @click="openEditor('api', $event)"
          >
            <span class="param-label">转换后端</span>
            <span class="param-value">{{ apiLabel }}</span>
          </button>
          <div v-else class="param-static" data-edit="api">
            <span class="param-label">转换后端</span>
            <span class="param-value">{{ apiLabel }}</span>
          </div>
        </div>

        <p v-if="inlineError && invalidField !== 'url'" class="error" role="alert">{{ inlineError }}</p>

        <section v-if="activeEditor" id="editor" class="editor" aria-label="编辑区">
          <div class="ed-head">
            <div class="ed-title-group">
              <h2 id="ed-title" class="ed-title">{{ edTitle }}</h2>
              <p class="note">{{ edNote }}</p>
            </div>
            <button type="button" class="textbtn" data-hint="收起参数编辑面板。" @click="closeEditor">完成</button>
          </div>

          <div v-if="activeEditor === 'config'" class="field">
            <div class="rows" role="radiogroup" aria-label="远程配置">
              <label class="row" data-hint="由后端决定使用哪套规则。">
                <input
                  type="radio"
                  name="remote"
                  value=""
                  :checked="!remoteConfig && !isShowRemoteConfig"
                  @change="selectRemote('')"
                />
                <span>后端默认配置</span>
              </label>
              <label v-for="option in remoteConfigOptions" :key="option.value" class="row" data-hint="采用这套预设规则。">
                <input
                  type="radio"
                  name="remote"
                  :value="option.value"
                  :checked="remoteConfig === option.value && !isShowRemoteConfig"
                  @change="selectRemote(option.value)"
                />
                <span>{{ option.text }}</span>
              </label>
              <label class="row" data-hint="显示用于填写规则地址的输入框。">
                <input
                  type="radio"
                  name="remote"
                  value="manual"
                  :checked="isShowRemoteConfig"
                  @change="selectRemote('manual')"
                />
                <span>自定义远程配置地址</span>
              </label>
            </div>
            <div v-if="isShowRemoteConfig" class="field">
              <label for="manual-remote-config">自定义远程配置地址</label>
              <input
                id="manual-remote-config"
                v-model.trim="remoteConfig"
                data-hint="填入要在转换时使用的规则地址。"
                class="input"
                placeholder="https://example.com/config.ini"
              />
            </div>
          </div>

          <div v-else-if="activeEditor === 'api'" class="field">
            <div class="rows" role="radiogroup" aria-label="订阅后端">
              <label class="row" data-hint="使用站点配置的转换后端。">
                <input
                  type="radio"
                  name="api"
                  :value="apiUrl"
                  :checked="!isCustomApi"
                  @change="selectApi(apiUrl)"
                />
                <span>默认后端 · {{ apiHost }}</span>
              </label>
              <label class="row" data-hint="显示用于填写后端地址的输入框。">
                <input
                  type="radio"
                  name="api"
                  value="manual"
                  :checked="isShowManualApiUrl"
                  @change="selectApi('manual')"
                />
                <span>自定义后端 API 地址</span>
              </label>
            </div>
            <div v-if="isShowManualApiUrl" class="field">
              <label for="manual-api-url">自定义后端 API 地址</label>
              <input
                id="manual-api-url"
                v-model.trim="api"
                data-hint="填入你信任的转换后端地址。"
                class="input"
                placeholder="https://converter.example.com"
              />
            </div>
          </div>

          <div v-else-if="activeEditor === 'more'" class="field">
            <div class="two">
              <div class="field">
                <label for="more-config-include">只保留包含这些词的节点</label>
                <input
                  id="more-config-include"
                  v-model="moreConfigDraft.include"
                  data-hint="用竖线分隔多个要保留的关键词。"
                  class="input"
                  placeholder="香港|日本"
                />
              </div>
              <div class="field">
                <label for="more-config-exclude">去掉包含这些词的节点</label>
                <input
                  id="more-config-exclude"
                  v-model="moreConfigDraft.exclude"
                  data-hint="用竖线分隔多个要排除的关键词。"
                  class="input"
                  placeholder="到期|剩余"
                />
              </div>
            </div>
            <div class="checks">
              <label class="check" data-hint="在节点名称中添加或移除地区表情。"><input id="emoji" v-model="moreConfigDraft.emoji" type="checkbox" /><span>Emoji</span></label>
              <label class="check" data-hint="切换节点的 UDP 选项。"><input id="udp" v-model="moreConfigDraft.udp" type="checkbox" /><span>开启 UDP</span></label>
              <label class="check" data-hint="切换输出节点的排序。"><input id="sort" v-model="moreConfigDraft.sort" type="checkbox" /><span>排序节点</span></label>
              <label class="check" data-hint="跳过证书检查会降低连接安全性。"><input id="scv" v-model="moreConfigDraft.scv" type="checkbox" /><span>关闭证书检查</span></label>
              <label class="check" data-hint="仅输出节点列表，而非完整配置。"><input id="nodelist" v-model="moreConfigDraft.list" type="checkbox" /><span>Node List</span></label>
            </div>
            <p class="note">保存后只要与默认不同，五个开关会一起写入链接，与现有产品一致。</p>
            <div class="ed-actions">
              <button type="button" class="solid" data-hint="将当前高级参数应用到转换链接。" @click="applyMoreConfig">保存高级参数</button>
              <button type="button" class="textbtn" data-hint="恢复默认参数并收起编辑区。" @click="resetMoreConfig">重置高级参数</button>
            </div>
          </div>
        </section>
      </div>

      <div class="card-section action-bar">
        <div class="action-buttons">
          <button
            type="submit"
            class="primary-btn primary-action-button"
            :data-hint="hasCurrentSubscriptionResult ? '复制已生成的订阅链接。' : '在本地生成并复制转换链接，不拉取订阅。'"
            :data-down="keyDown"
            :disabled="isSubscriptionCopying"
            @pointerdown="keyPressed = true"
            @pointerup="keyPressed = false"
            @pointercancel="keyPressed = false"
            @pointerleave="keyPressed = false"
            @click="handleKeyClick"
          >
            {{ subscriptionActionLabel }}
          </button>

          <button
            v-if="shortLinksEnabled"
            type="button"
            class="secondary-btn secondary-action-button result-action-button"
            :data-hint="hasCurrentShortUrl ? '复制已生成的短链。' : '把转换链接发送到短链服务。'"
            :disabled="isGeneratingShortUrl || isShortCopying || shortRateLimitSeconds > 0"
            :aria-busy="isGeneratingShortUrl"
            @click="handleShortUrlAction"
          >
            {{ shortActionLabel }}
          </button>
        </div>

        <p class="status" :data-tone="statusTone" role="status" aria-live="polite">{{ statusText }}</p>
      </div>

      <footer class="output-tray">
        <div class="tray-head">
          <span class="tray-title">转换链接预览</span>
          <div class="tray-controls">
            <button
              v-if="hasCurrentSubscriptionResult && !isCustomApi"
              type="button"
              class="textbtn tray-btn"
              :disabled="Boolean(checkController)"
              data-hint="请求后端检查来源和转换结果。"
              @click="checkSubscription()"
            >
              {{ checkController ? '检查中…' : '检查订阅' }}
            </button>
            <button
              v-if="displayLink && canExpandLink"
              type="button"
              class="linktoggle"
              data-hint="切换预览链接的显示长度。"
              aria-controls="link"
              :aria-expanded="linkExpanded"
              @click="linkExpanded = !linkExpanded"
            >
              {{ linkExpanded ? '收起' : '展开' }}
            </button>
          </div>
        </div>

        <div class="linkrow" :data-empty="!displayLink" :data-open="linkExpanded">
          <p id="link" class="link" :title="displayLink">
            {{ displayLink || '补全订阅后显示链接' }}
          </p>
        </div>

        <div v-if="requiresManualLink" class="manual">
          <p>浏览器没有允许写入剪贴板。下面是完整链接，已全选，按 ⌘C / Ctrl+C 复制。</p>
          <textarea
            ref="manualText"
            data-hint="可在这里手动复制完整链接。"
            class="input"
            :value="result.subUrl"
            readonly
            rows="2"
            aria-label="完整链接"
          ></textarea>
        </div>

        <p v-if="hasCurrentShortUrl" class="shortline">
          <span>短链</span>
          <a :href="result.shortUrl" data-hint="在新窗口打开生成的短链。" target="_blank" rel="noreferrer">{{ result.shortUrl }}</a>
          <span v-if="shortUrlExpiryLabel">有效期至 {{ shortUrlExpiryLabel }}</span>
        </p>

        <TurnstileChallenge
          v-if="shortLinksEnabled && shortChallenge"
          :key="shortChallengeKey"
          :site-key="shortChallenge.siteKey || turnstileSiteKey"
          :message="shortStatusMessage"
          @token="retryShortLink"
          @error="handleChallengeError"
        />
        <p v-else-if="shortStatusMessage" class="shortmsg" role="status" aria-live="polite">
          {{ shortStatusMessage }}
        </p>

        <div class="visually-hidden">
          <label for="converted-sub-url">转换链接</label>
          <input id="converted-sub-url" :value="displayLink" readonly tabindex="-1" />
          <label for="short-url-result">短链</label>
          <input id="short-url-result" :value="result.shortUrl" readonly tabindex="-1" />
        </div>

        <div v-if="hasCurrentSubscriptionResult" class="import-guide">
          <p>{{ importHint }}</p>
          <p v-if="target === 'clash'">原生校验基线：Mihomo v1.19.32。</p>
          <p v-else-if="target === 'singbox'">原生校验基线：sing-box 1.14.7；1.15.0-alpha.16 仅预发行验证。</p>
          <p v-else-if="target === 'surge&ver=6' || target === 'shadowrocket'">已验证 HTTP 拉取；尚无该 App 真机导入与刷新的验收记录。</p>
          <p>如果服务商已提供同客户端的原生订阅且无需改规则，优先直接导入原链接。用模板重新生成配置时，专用 DNS、ECH 或规则可能丢失。</p>
          <p v-if="isCustomApi">自定义后端不在这里检查，请在客户端导入验证。</p>
          <p v-if="!isCustomApi && checkMessage" role="status">{{ checkMessage }}</p>
          <InspectionResult :report="inspectionReport" :can-copy-original="canCopyOriginal" @copy-original="copyOriginal" />
          <details v-if="canOfferOverlay" class="inspection-details">
            <summary data-hint="查看同格式覆写选项。">Mihomo 同格式覆写</summary>
            <p>只对下方指定的域名在最前面加一条直连规则，保留原配置其他字段。覆写链接按请求重新读取原订阅。</p>
            <label for="native-direct-domain">精确直连域名（可留空）</label>
            <input id="native-direct-domain" v-model.trim="overlayDomain" data-hint="为一个精确域名添加直连规则。" class="input" placeholder="example.test" maxlength="253" />
            <label class="check" data-hint="去除完全相同的内联节点。"><input v-model="overlayDedupe" type="checkbox" /><span>只合并名称和完整配置都相同的内联节点</span></label>
            <button type="button" class="textbtn" :disabled="Boolean(checkController) || (!overlayDomain && !overlayDedupe)" data-hint="请求后端检查覆写会改变哪些条目。" @click="previewOverlay">预览覆写</button>
            <p v-if="overlayReport" role="status">预览：新增 {{ overlayReport.rulesAdded }} 条规则，合并 {{ overlayReport.duplicates }} 个完全相同的节点。</p>
            <button v-if="overlayReport" type="button" class="textbtn" data-hint="把已预览的覆写链接复制到剪贴板。" @click="copyOverlay">确认并复制覆写链接</button>
          </details>
          <p v-if="inspectionActionMessage" role="status">{{ inspectionActionMessage }}</p>
        </div>
      </footer>
    </section>

    <section class="toolbox-card" aria-label="更多工具">
      <DirectImport :input="urls" :target="target" />
      <LocalConfig />
      <ManagedSubscriptions
        v-if="managedLinksEnabled"
        :conversion-url="hasCurrentSubscriptionResult && !isCustomApi ? (overlayReport ? overlayLink : result.subUrl) : ''"
        :allow-snapshots="managedSnapshotsEnabled"
      />
    </section>
  </form>
</template>

<script>
import { nextTick } from 'vue';
import TurnstileChallenge from '@/components/turnstile/TurnstileChallenge.vue';
import DirectImport from '@/features/conversion/DirectImport.vue';
import InspectionResult from '@/features/conversion/InspectionResult.vue';
import LocalConfig from '@/features/conversion/LocalConfig.vue';
import ManagedSubscriptions from '@/features/short-link/ManagedSubscriptions.vue';
import { canUseOriginal, nativeOverlayUrl, normalizeInspection } from '@/features/conversion/inspection';
import { resolveRuntimeConfig } from '@/runtime/config';
import { copyText } from '@/features/clipboard/copy';
import { TARGET_OPTIONS, createDefaultMoreConfig } from '@/features/conversion/options';
import { createShortLinkClient } from '@/features/short-link/client';
import { createShortLinkWorkflow } from '@/features/short-link/workflow';
import {
  COPY_STATUS,
  createEmptyResultState,
  getCopyFeedback,
  getShortActionLabel,
  getSubscriptionActionLabel,
} from './actionState.js';
import {
  createConversionInputKey,
  formatUrlsLabel,
  hasCurrentConversionResult,
  hasCurrentShortUrlResult,
  matchesConversionInput,
  normalizeApi,
  prepareConversion,
} from './index.js';

const runtimeConfig = resolveRuntimeConfig(window);
const IMPORT_HINTS = {
  clash: '在 Mihomo 客户端的配置管理中，从 URL 导入并启用；若结果引用原订阅作为节点源，该源也必须兼容 Mihomo。',
  stash: '从 URL 导入 Stash 配置；分流规则在配置中，节点来自内联列表或所引用的 Provider。',
  v2rayn: '在订阅分组中添加链接并更新节点。节点订阅不包含客户端的路由规则。',
  v2rayng: '添加订阅并更新节点。节点订阅不包含客户端的路由规则。',
  mixed: '按节点订阅导入。分享链接列表不包含策略组或分流规则。',
  singbox: '在 sing-box 客户端中新建远程配置并粘贴链接；版本兼容性以客户端校验为准。',
  'surge&ver=6': '在 Surge 中从 URL 下载远程配置，再检查并启用。',
  shadowrocket: '在 Shadowrocket 添加订阅链接；这是节点订阅，不含完整的 DNS、分流规则配置。',
};
const CHECK_CONTENT_TYPES = /^(?:application\/(?:json|octet-stream|yaml)|text\/(?:plain|yaml|x-yaml))$/u;
const ERROR_MESSAGES = {
  missingUrls: '请先输入订阅链接或节点。',
  invalidRuntimeApi: '后端服务配置无效，请检查运行时配置。',
  invalidApi: '请检查后端 API 地址，或选择默认后端服务。',
  missingRemoteConfig: '请先输入远程配置地址，或选择后端默认配置。',
  invalidRemoteConfig: '请检查远程配置地址，或选择后端默认配置。',
};
const ERROR_FIELDS = {
  missingUrls: 'url',
  invalidApi: 'api',
  missingRemoteConfig: 'config',
  invalidRemoteConfig: 'config',
};

const MAX_CHECK_PROBLEM_BYTES = 4096;
const CHECK_TIMEOUT_HINT = '等待后端响应超时。请稍后重试；如果仍然超时，请检查默认后端是否可访问。';

async function readCheckProblem(body) {
  if (!body) return null;
  const reader = body.getReader();
  const decoder = new TextDecoder();
  let bytes = 0;
  let text = '';
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) return JSON.parse(text + decoder.decode());
      bytes += value.byteLength;
      if (bytes > MAX_CHECK_PROBLEM_BYTES) return null;
      text += decoder.decode(value, { stream: true });
    }
  } catch {
    return null;
  } finally {
    reader.releaseLock();
  }
}

async function subscriptionCheckMessage(response) {
  try {
    const type = response.headers.get('content-type')?.split(';', 1)[0].trim().toLowerCase() ?? '';
    if (response.status === 200) {
      if (!CHECK_CONTENT_TYPES.test(type) || response.headers.get('content-length') === '0') {
        return '后端未返回预期的配置。';
      }
      return '后端已返回配置；请在客户端导入验证。';
    }

    const fallback = `订阅检查失败（HTTP ${response.status}）。请核对订阅链接和所选客户端格式后重试。`;
    if (type !== 'application/problem+json') return fallback;
    const problem = await readCheckProblem(response.body);
    if (problem?.status !== response.status) return fallback;

    switch (problem.code) {
      case 'upstream_timeout':
        return '后端转换超时，请稍后重试；多条订阅可拆成单条检查。';
      case 'dns_timeout':
        return '后端解析订阅或远程配置域名超时，请稍后重试。';
      case 'dns_unresolvable':
        return '后端无法解析订阅或远程配置的域名。请核对地址，或尝试恢复默认规则。';
      case 'rate_limited':
        return Number.isSafeInteger(problem.retryAfterSeconds) && problem.retryAfterSeconds > 0
          ? `检查过于频繁，请在 ${problem.retryAfterSeconds} 秒后重试。`
          : '检查过于频繁，请稍后重试。';
      case 'concurrency_limited':
        return '转换服务正忙，请稍后重试。';
      case 'private_address':
        return '后端不允许访问私网地址，请改用公网 HTTPS 订阅或远程配置地址。';
      case 'url_not_allowed':
        return '输入不符合后端访问策略，请检查是否使用公网 HTTPS 地址或受支持的节点链接。';
      case 'upstream_error':
        return '后端未能生成配置，无法确定具体原因。请确认原订阅可用，再核对客户端格式和远程配置。';
      default:
        return fallback;
    }
  } finally {
    void response.body?.cancel().catch(() => {});
  }
}

function hostOf(value) {
  try {
    return new URL(value).host;
  } catch {
    return value;
  }
}

function maskToken(url) {
  // 订阅和规则地址的路径、查询甚至节点内容都可能是凭据；仅显示非敏感参数。
  return url.replace(/([?&](?:url|config|token|access_token|key)=)[^&#]+/giu, '$1••••');
}

export default {
  name: 'SubTable',
  components: { DirectImport, InspectionResult, LocalConfig, ManagedSubscriptions, TurnstileChallenge },
  data() {
    return {
      placeholder: '每行一条订阅链接或节点',
      targetOptions: TARGET_OPTIONS.map((option) => ({ ...option })),
      apiUrl: runtimeConfig.apiUrl,
      remoteConfigOptions: runtimeConfig.remoteConfigOptions,
      shortLinksEnabled: runtimeConfig.shortLinksEnabled,
      managedLinksEnabled: runtimeConfig.managedLinksEnabled,
      managedSnapshotsEnabled: runtimeConfig.managedSnapshotsEnabled,
      customBackendEnabled: runtimeConfig.customBackendEnabled,
      turnstileSiteKey: runtimeConfig.turnstileSiteKey,
      moreConfig: createDefaultMoreConfig(),
      moreConfigDraft: createDefaultMoreConfig(),
      activeEditor: null,
      lastTrigger: null,
      showExtraTargets: false,
      inlineError: '',
      invalidField: '',
      showToken: false,
      linkExpanded: false,
      keyPressed: false,
      instantAction: false,
      instantTimer: null,
      isShowRemoteConfig: false,
      isShowManualApiUrl: false,
      isGeneratingShortUrl: false,
      shortLinkAbortController: null,
      checkController: null,
      checkMessage: '',
      inspectionReport: null,
      inspectionActionMessage: '',
      overlayDomain: '',
      overlayDedupe: false,
      overlayPreview: null,
      shortChallenge: null,
      shortChallengeKey: 0,
      shortStatusMessage: '',
      shortRateLimitSeconds: 0,
      shortRateLimitTimer: null,
      shortLinkWorkflow: runtimeConfig.shortLinksEnabled
        ? createShortLinkWorkflow({
            client: createShortLinkClient(),
            copy: copyText,
          })
        : null,
      result: createEmptyResultState(),
      urls: '',
      api: runtimeConfig.apiUrl,
      target: 'clash',
      remoteConfig: '',
    };
  },
  computed: {
    conversionInput() {
      return {
        urls: this.urls,
        api: this.api,
        apiUrl: this.apiUrl,
        customBackendEnabled: this.customBackendEnabled,
        isShowRemoteConfig: this.isShowRemoteConfig,
        target: this.target,
        remoteConfig: this.remoteConfig,
        isShowMoreConfig: this.hasAppliedMoreConfig,
        moreConfig: this.moreConfig,
      };
    },
    hasAppliedMoreConfig() {
      const defaults = createDefaultMoreConfig();
      return Object.keys(defaults).some((key) => this.moreConfig[key] !== defaults[key]);
    },
    commonTargets() {
      return this.targetOptions.filter((option) => option.common);
    },
    extraTargets() {
      return this.targetOptions.filter((option) => !option.common);
    },
    isExtraTargetSelected() {
      return this.extraTargets.some((option) => option.value === this.target);
    },
    extraTargetsToggleLabel() {
      return this.showExtraTargets ? '收起更多格式' : `更多格式 (${this.extraTargets.length})`;
    },
    targetOption() {
      return this.targetOptions.find((option) => option.value === this.target) || this.targetOptions[0];
    },
    targetLabel() {
      return this.targetOption?.text || this.target;
    },
    targetAccent() {
      return this.targetOption?.accent || '#7cc7ff';
    },
    importHint() {
      const step = this.moreConfig.list
        ? '已选 Node List；不是完整配置，请按客户端的节点列表方式使用。'
        : IMPORT_HINTS[this.target] ?? '在客户端的远程订阅或配置管理中粘贴链接。';
      return `${this.targetLabel}：${step}`;
    },
    remoteLabel() {
      if (!this.remoteConfig) return this.isShowRemoteConfig ? '自定义地址待填写' : '后端默认';
      return this.remoteConfigOptions.find((option) => option.value === this.remoteConfig)?.text || hostOf(this.remoteConfig);
    },
    moreSummary() {
      if (!this.hasAppliedMoreConfig) return '按默认';
      const parts = [];
      if (this.moreConfig.include) parts.push('只保留「' + this.moreConfig.include + '」');
      if (this.moreConfig.exclude) parts.push('排除「' + this.moreConfig.exclude + '」');
      const defaults = createDefaultMoreConfig();
      const changed = ['emoji', 'udp', 'sort', 'scv', 'list'].filter(
        (key) => this.moreConfig[key] !== defaults[key],
      );
      if (changed.length) parts.push(changed.length + ' 个开关');
      return parts.length ? parts.slice(0, 2).join('，') : '按默认';
    },
    urlsLabel() {
      return formatUrlsLabel(this.urls);
    },
    apiHost() {
      return hostOf(this.apiUrl);
    },
    isCustomApi() {
      return this.isShowManualApiUrl || normalizeApi(this.api) !== normalizeApi(this.apiUrl);
    },
    apiLabel() {
      return this.isCustomApi ? hostOf(this.api) || '自定义后端' : `默认 · ${this.apiHost}`;
    },
    singleSourceUrl() {
      const sources = this.urls.split(/[|\r\n]+/u).map((part) => part.trim()).filter(Boolean);
      if (sources.length !== 1) return '';
      try {
        const url = new URL(sources[0]);
        return url.protocol === 'https:' && !url.username && !url.password && !sources[0].includes('#') ? sources[0] : '';
      } catch {
        return '';
      }
    },
    canCopyOriginal() {
      return Boolean(this.singleSourceUrl && !this.remoteConfig && !this.hasAppliedMoreConfig && canUseOriginal(this.inspectionReport, this.target));
    },
    canOfferOverlay() {
      return this.canCopyOriginal && this.target === 'clash';
    },
    overlayLink() {
      return this.canOfferOverlay ? nativeOverlayUrl(this.result.subUrl, this.singleSourceUrl, this.overlayDomain, this.overlayDedupe) : '';
    },
    overlayReport() {
      return this.overlayPreview?.url === this.overlayLink ? this.overlayPreview.changes : null;
    },
    hasCurrentSubscriptionResult() {
      return hasCurrentConversionResult(this.result, this.conversionInput);
    },
    hasCurrentShortUrl() {
      return this.shortLinksEnabled && hasCurrentShortUrlResult(this.result, this.conversionInput);
    },
    preparedConversion() {
      return prepareConversion(this.conversionInput);
    },
    displaySourceUrl() {
      return this.hasCurrentSubscriptionResult ? this.result.subUrl : this.preparedConversion.subUrl || '';
    },
    displayLink() {
      if (!this.displaySourceUrl) return '';
      return this.showToken ? this.displaySourceUrl : maskToken(this.displaySourceUrl);
    },
    canExpandLink() {
      return this.displayLink.length > 110;
    },
    isSubscriptionCopying() {
      return this.result.subscriptionCopyStatus === COPY_STATUS.COPYING;
    },
    isShortCopying() {
      return this.result.shortCopyStatus === COPY_STATUS.COPYING;
    },
    requiresManualLink() {
      return this.hasCurrentSubscriptionResult && this.result.subscriptionCopyStatus === COPY_STATUS.MANUAL;
    },
    keyLocked() {
      return this.keyPressed || (this.hasCurrentSubscriptionResult && this.isSubscriptionCopied);
    },
    keyDown() {
      return this.keyLocked ? 'true' : 'false';
    },
    isSubscriptionCopied() {
      return this.result.subscriptionCopyStatus === COPY_STATUS.COPIED;
    },
    subscriptionActionLabel() {
      if (this.hasCurrentSubscriptionResult && this.result.subscriptionCopyStatus === COPY_STATUS.MANUAL) {
        return '复制订阅';
      }
      return getSubscriptionActionLabel({
        hasResult: this.hasCurrentSubscriptionResult,
        copyStatus: this.result.subscriptionCopyStatus,
      });
    },
    shortActionLabel() {
      if (this.shortRateLimitSeconds > 0) return `请等待 ${this.shortRateLimitSeconds} 秒`;
      return getShortActionLabel({
        hasShortUrl: this.hasCurrentShortUrl,
        copyStatus: this.result.shortCopyStatus,
        isGenerating: this.isGeneratingShortUrl,
      });
    },
    statusText() {
      if (this.requiresManualLink) return '链接已生成，请手动复制';
      return (
        getCopyFeedback({ resource: '短链', copyStatus: this.result.shortCopyStatus }) ||
        getCopyFeedback({ resource: '订阅链接', copyStatus: this.result.subscriptionCopyStatus })
      );
    },
    statusTone() {
      return this.result.subscriptionCopyStatus === COPY_STATUS.MANUAL ? 'manual' : 'success';
    },
    shortUrlExpiryLabel() {
      if (!this.result.shortUrlExpiresAt) return '';
      return new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium' }).format(
        new Date(this.result.shortUrlExpiresAt)
      );
    },
    edTitle() {
      return {
        config: '远程配置',
        api: '订阅后端',
        more: '高级参数',
      }[this.activeEditor] || '';
    },
    edNote() {
      return {
        config: '默认规则按输出格式生成；节点订阅不携带分流规则。选择自定义时需填写完整配置地址。',
        api: '默认使用运行时地址；自定义需要填写完整地址。',
        more: '保存后只要与默认不同，五个开关会一起写入链接。',
      }[this.activeEditor] || '';
    },
  },
  watch: {
    conversionInput: {
      deep: true,
      handler() {
        this.shortLinkAbortController?.abort();
        this.checkController?.abort();
        this.checkController = null;
        this.checkMessage = '';
        this.inspectionReport = null;
        this.inspectionActionMessage = '';
        this.overlayPreview = null;
        this.overlayDomain = '';
        this.overlayDedupe = false;
        if (this.shortChallenge) {
          this.shortChallenge = null;
          this.shortStatusMessage = '';
        }
        this.clearShortRateLimit();
        this.result.subscriptionCopyStatus = COPY_STATUS.IDLE;
        this.result.shortCopyStatus = COPY_STATUS.IDLE;
        this.inlineError = '';
        this.invalidField = '';
      },
    },
  },
  mounted() {
    window.addEventListener('keydown', this.handleGlobalKeydown);
  },
  beforeUnmount() {
    window.removeEventListener('keydown', this.handleGlobalKeydown);
    if (this.instantTimer !== null) clearTimeout(this.instantTimer);
    this.shortLinkAbortController?.abort();
    this.checkController?.abort();
    this.checkController = null;
    this.clearShortRateLimit();
  },
  methods: {
    flashInstant(duration = 240) {
      this.instantAction = true;
      if (this.instantTimer !== null) clearTimeout(this.instantTimer);
      this.instantTimer = setTimeout(() => {
        this.instantAction = false;
        this.instantTimer = null;
      }, duration);
    },
    handleKeyClick(event) {
      if (event.detail === 0) this.flashInstant(600);
    },
    openEditor(kind, event) {
      if (event?.detail === 0) this.flashInstant();
      this.lastTrigger = event?.currentTarget || null;
      this.inlineError = '';
      this.invalidField = '';
      if (this.activeEditor === kind) {
        this.closeEditor();
        return;
      }
      this.activeEditor = kind;
      if (kind === 'more') this.moreConfigDraft = { ...this.moreConfig };
      if (kind === 'config') {
        this.isShowRemoteConfig =
          this.isShowRemoteConfig ||
          (Boolean(this.remoteConfig) &&
            !this.remoteConfigOptions.some((option) => option.value === this.remoteConfig));
      }
      if (kind === 'api') this.isShowManualApiUrl = this.isCustomApi;
      nextTick(() => {
        const first = document.querySelector('#editor input, #editor textarea');
        first?.focus({ preventScroll: true });
      });
    },
    closeEditor() {
      this.activeEditor = null;
      nextTick(() => this.lastTrigger?.focus?.({ preventScroll: true }));
    },
    handleGlobalKeydown(event) {
      if (event.key === 'Escape' && this.activeEditor) {
        event.preventDefault();
        this.flashInstant();
        this.closeEditor();
      }
      if ((event.metaKey || event.ctrlKey) && event.key === 'Enter') {
        event.preventDefault();
        this.flashInstant(600);
        void this.handleSubscriptionAction();
      }
    },
    selectTarget(value) {
      this.target = value;
    },
    selectRemote(value) {
      if (value === 'manual') {
        this.isShowRemoteConfig = true;
        this.remoteConfig = '';
        return;
      }
      this.isShowRemoteConfig = false;
      this.remoteConfig = value;
      this.closeEditor();
    },
    selectApi(value) {
      if (value === 'manual') {
        this.isShowManualApiUrl = true;
        this.api = '';
        return;
      }
      this.isShowManualApiUrl = false;
      this.api = value;
      this.closeEditor();
    },
    applyMoreConfig() {
      this.moreConfig = { ...this.moreConfigDraft };
      this.closeEditor();
    },
    resetMoreConfig() {
      const defaults = createDefaultMoreConfig();
      this.moreConfig = { ...defaults };
      this.moreConfigDraft = { ...defaults };
      this.closeEditor();
    },
    async copyResult(url, resource) {
      if (!url) return false;
      const statusField = resource === 'short' ? 'shortCopyStatus' : 'subscriptionCopyStatus';
      this.result[statusField] = COPY_STATUS.COPYING;
      try {
        await copyText(url);
        this.result[statusField] = COPY_STATUS.COPIED;
        return true;
      } catch {
        this.result[statusField] = COPY_STATUS.MANUAL;
        if (resource === 'subscription') {
          await nextTick();
          const textarea = this.$refs.manualText;
          textarea?.focus?.({ preventScroll: true });
          textarea?.select?.();
        }
        return false;
      }
    },
    async handleSubscriptionAction() {
      if (this.hasCurrentSubscriptionResult) {
        await this.copyResult(this.result.subUrl, 'subscription');
        return;
      }
      await this.getSubUrl();
    },
    async copyOriginal() {
      if (this.canCopyOriginal) await this.copyInspectedLink(this.singleSourceUrl, '已复制原始订阅链接。');
    },
    async copyOverlay() {
      if (this.overlayReport) await this.copyInspectedLink(this.overlayLink, '已复制覆写链接。');
    },
    async copyInspectedLink(url, message) {
      try {
        await copyText(url);
        this.inspectionActionMessage = message;
      } catch {
        this.inspectionActionMessage = '无法写入剪贴板，请检查浏览器权限。';
      }
    },
    async previewOverlay() {
      if (!this.canOfferOverlay || (!this.overlayDomain && !this.overlayDedupe)) return;
      await this.checkSubscription(this.overlayLink);
    },
    async checkSubscription(overlay = '') {
      if (!this.hasCurrentSubscriptionResult || this.isCustomApi || this.checkController) return;
      const controller = new AbortController();
      this.checkController = controller;
      this.checkMessage = '';
      this.inspectionActionMessage = '';
      if (overlay) this.overlayPreview = null;
      else this.inspectionReport = null;
      const timeout = setTimeout(() => controller.abort(), 15_000);
      try {
        const url = new URL(overlay || this.result.subUrl);
        url.searchParams.set('inspect', '1');
        const localDevelopment = import.meta.env.DEV && url.protocol === 'http:' &&
          (url.hostname === '127.0.0.1' || url.hostname === 'localhost');
        const response = await fetch(localDevelopment ? url.pathname + url.search : url.toString(), {
          cache: 'no-store',
          credentials: 'omit',
          redirect: 'error',
          referrerPolicy: 'no-referrer',
          signal: controller.signal,
        });
        const isJSON = response.status === 200 && response.headers.get('content-type')?.split(';', 1)[0].trim().toLowerCase() === 'application/json';
        const report = isJSON ? normalizeInspection(await readCheckProblem(response.body)) : null;
        if (report && this.checkController === controller && !controller.signal.aborted) {
          if (overlay) {
            this.overlayPreview = report.changes ? { url: overlay, changes: report.changes } : null;
            if (!report.changes) this.checkMessage = '不能预览覆写：请核对域名与源配置。';
          } else {
            this.inspectionReport = report;
          }
          return;
        }
        const message = overlay ? '后端未能预览覆写。' : await subscriptionCheckMessage(response);
        if (this.checkController === controller) {
          this.checkMessage = controller.signal.aborted ? CHECK_TIMEOUT_HINT : message;
        }
      } catch {
        if (this.checkController === controller) {
          this.checkMessage = controller.signal.aborted
            ? CHECK_TIMEOUT_HINT
            : '无法检查订阅，请先确认默认后端可访问，再重试。';
        }
      } finally {
        clearTimeout(timeout);
        if (this.checkController === controller) this.checkController = null;
      }
    },
    async handleShortUrlAction() {
      if (
        !this.shortLinksEnabled ||
        !this.shortLinkWorkflow ||
        this.isGeneratingShortUrl ||
        this.isShortCopying ||
        this.shortRateLimitSeconds > 0
      ) return;
      if (this.hasCurrentShortUrl) {
        await this.copyResult(this.result.shortUrl, 'short');
        return;
      }
      await this.getShortUrl();
    },
    getConverter() {
      const prepared = this.preparedConversion;
      if (!prepared.ok) {
        this.inlineError = ERROR_MESSAGES[prepared.error] || '转换失败，请检查输入。';
        this.invalidField = ERROR_FIELDS[prepared.error] || '';
        return false;
      }
      this.api = prepared.api;
      this.result = createEmptyResultState();
      this.shortChallenge = null;
      this.shortStatusMessage = '';
      this.clearShortRateLimit();
      this.result.subUrl = prepared.subUrl;
      this.result.conversionKey = createConversionInputKey(this.conversionInput);
      this.inlineError = '';
      this.invalidField = '';
      return true;
    },
    async getSubUrl() {
      if (!this.getConverter()) return;
      await this.copyResult(this.result.subUrl, 'subscription');
    },
    async getShortUrl(challengeToken) {
      if (!this.shortLinksEnabled || !this.shortLinkWorkflow) return;
      if (!this.hasCurrentSubscriptionResult && !this.getConverter()) return;
      const requestConversionKey = this.result.conversionKey;
      const requestSubUrl = this.result.subUrl;
      const abortController = new AbortController();
      this.shortLinkAbortController?.abort();
      this.shortLinkAbortController = abortController;
      this.isGeneratingShortUrl = true;
      this.result.shortCopyStatus = COPY_STATUS.IDLE;
      this.shortStatusMessage = '';
      try {
        const outcome = await this.shortLinkWorkflow.execute({
          url: requestSubUrl,
          conversionKey: requestConversionKey,
          challengeToken,
          isCurrent: (conversionKey) => matchesConversionInput(conversionKey, this.conversionInput),
          signal: abortController.signal,
        });
        if (outcome.kind === 'stale') return;
        if (outcome.kind === 'challenge') {
          this.shortChallenge = outcome.challenge;
          this.shortStatusMessage = outcome.message;
          this.shortChallengeKey += 1;
          return;
        }
        if (outcome.kind === 'error') {
          this.shortChallenge = null;
          if (
            outcome.code === 'rate_limited' &&
            Number.isInteger(outcome.retryAfterSeconds) &&
            outcome.retryAfterSeconds > 0
          ) {
            this.startShortRateLimit(outcome.retryAfterSeconds);
            this.shortStatusMessage = `短链请求过于频繁，请在 ${outcome.retryAfterSeconds} 秒后重试。`;
          } else {
            this.shortStatusMessage = outcome.message;
          }
          return;
        }

        this.clearShortRateLimit();
        this.shortChallenge = null;
        this.result.shortUrl = outcome.result.shortUrl;
        this.result.shortUrlExpiresAt = outcome.result.expiresAt;
        this.result.shortUrlConversionKey = requestConversionKey;
        this.result.shortCopyStatus = outcome.copied ? COPY_STATUS.COPIED : COPY_STATUS.MANUAL;
      } finally {
        if (this.shortLinkAbortController === abortController) {
          this.shortLinkAbortController = null;
          this.isGeneratingShortUrl = false;
        }
      }
    },
    startShortRateLimit(seconds) {
      this.clearShortRateLimit();
      this.shortRateLimitSeconds = Math.ceil(seconds);
      this.shortRateLimitTimer = setInterval(() => {
        if (this.shortRateLimitSeconds <= 1) {
          this.clearShortRateLimit();
          return;
        }
        this.shortRateLimitSeconds -= 1;
      }, 1000);
    },
    clearShortRateLimit() {
      if (this.shortRateLimitTimer !== null) clearInterval(this.shortRateLimitTimer);
      this.shortRateLimitTimer = null;
      this.shortRateLimitSeconds = 0;
    },
    retryShortLink(token) {
      if (!this.shortLinksEnabled) return;
      void this.getShortUrl(token);
    },
    handleChallengeError() {
      if (!this.shortLinksEnabled) return;
      this.shortStatusMessage = '验证服务暂时不可用，请稍后重试。';
      this.shortChallenge = null;
    },
  },
};
</script>

<style scoped src="./subTableModern.css"></style>
