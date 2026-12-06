<template>
  <details v-if="input.trim() && directTarget" class="direct-import">
    <summary data-hint="查看如何让客户端直接从原站更新节点。">生成客户端直拉配置</summary>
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
      <button type="button" class="textbtn" :disabled="!confirmed" data-hint="下载含原地址的配置；请勿分享。" @click="download">下载客户端直拉配置</button>
    </template>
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
.direct-import {
  margin-block: 0.75rem;
  font-size: 0.875rem;
  overflow-wrap: anywhere;
}
.direct-import summary {
  cursor: pointer;
}
.direct-import p {
  margin-block: 0.35rem;
}
</style>
