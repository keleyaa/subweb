<template>
  <details v-if="input.trim() && directTarget" class="direct-import tool-drawer">
    <summary data-hint="查看如何让客户端直接从原站更新节点。">生成客户端直拉配置</summary>
    <div class="drawer-body">
      <p>原链接能在客户端直接导入时，无需转换，也无需生成此文件。</p>
      <p v-if="!directConfig">仅支持一条可嵌入此格式的 HTTPS 订阅链接，不支持合并或节点分享链接。</p>
      <template v-else>
        <p v-if="target === 'stash'">在 Stash 中另建配置并更新节点，在「手动切换」组选择节点后启用。节点由设备从原站拉取，分流使用 Subweb 内置默认规则，不应用页面所选的远程规则或高级参数。</p>
        <p v-else>下载最小配置，先在 App 中另建配置、更新节点并在 Subweb 分组中选中节点，再启用。手动组含 DIRECT（直连）选项。App 自行访问原站，Subweb 不拉取、不转换；当前规则和高级选项不应用。</p>
        <p>文件含原链接，可能包含令牌，请勿分享。文件不继承原配置的 DNS、分流等顶层设置。</p>
        <label class="check" data-hint="确认原站返回此客户端能读取的格式。">
          <input v-model="confirmed" type="checkbox" />
          <span>我确认原链接返回{{ directTarget.sourceFormat }}</span>
        </label>
        <div class="drawer-actions">
          <button type="button" class="textbtn" :disabled="!confirmed" data-hint="下载含原地址的配置；请勿分享。" @click="download">下载客户端直拉配置</button>
        </div>
      </template>
    </div>
  </details>
</template>

<script setup>
import { computed, ref, watch } from 'vue';
import { createDirectConfig, downloadLocalFile, getDirectTarget } from './directImport';

const props = defineProps({
  input: { type: String, required: true },
  target: { type: String, required: true },
});
const directTarget = computed(() => getDirectTarget(props.target));
const directConfig = computed(() => createDirectConfig(props.target, props.input));
const confirmed = ref(false);

watch([() => props.input, () => props.target], () => {
  confirmed.value = false;
});

function download() {
  if (confirmed.value && directConfig.value) downloadLocalFile(directConfig.value);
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
