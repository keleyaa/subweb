<template>
  <details v-if="input.trim()" class="direct-import">
    <summary>原样导入或客户端直拉</summary>
    <p v-if="!original">请输入一条有效的 HTTPS 订阅链接，不支持合并或节点分享链接。</p>
    <template v-else>
      <p>原链接能在目标 App 导入时，可直接使用。Subweb 不修改地址，也不检查兼容性。</p>
      <button type="button" class="textbtn" @click="copyOriginal">复制原订阅</button>
      <p v-if="message" role="status">{{ message }}</p>
      <label v-if="manual">
        手动复制原订阅
        <textarea ref="manualField" :value="original" readonly rows="2" class="input" />
      </label>
      <template v-if="directTarget">
        <p v-if="!directConfig">该地址不能安全嵌入此客户端的配置，请使用原样导入或服务器转换。</p>
        <template v-else>
          <p>下载最小配置，先在 App 中另建配置、更新节点并在 Subweb 分组中选中节点，再启用。手动组含 DIRECT（直连）选项。App 自行访问原站，Subweb 不拉取、不转换；当前规则和高级选项不应用。</p>
          <p>文件含原链接，可能包含令牌，请勿分享。文件不继承原配置的 DNS、分流等顶层设置。</p>
          <label class="check">
            <input v-model="confirmed" type="checkbox" />
            <span>我确认原链接返回{{ directTarget.sourceFormat }}</span>
          </label>
          <button type="button" class="textbtn" :disabled="!confirmed" @click="download">下载客户端直拉配置</button>
        </template>
      </template>
      <p v-else>此目标不生成直拉配置。请在 App 中添加兼容的原订阅或原生完整配置。</p>
    </template>
  </details>
</template>

<script setup>
import { computed, nextTick, ref, watch } from 'vue';
import { copyText } from '@/features/clipboard/copy';
import { createDirectConfig, getDirectTarget, getOriginalUrl } from './directImport';

const props = defineProps({
  input: { type: String, required: true },
  target: { type: String, required: true },
});
const original = computed(() => getOriginalUrl(props.input));
const directTarget = computed(() => getDirectTarget(props.target));
const directConfig = computed(() => createDirectConfig(props.target, props.input));
const confirmed = ref(false);
const message = ref('');
const manual = ref(false);
const manualField = ref(null);
let revision = 0;

watch([() => props.input, () => props.target], () => {
  revision += 1;
  confirmed.value = false;
  message.value = '';
  manual.value = false;
});

async function copyOriginal() {
  if (!original.value) return;
  const attempt = ++revision;
  try {
    await copyText(original.value);
    if (attempt !== revision) return;
    manual.value = false;
    message.value = '已复制原订阅，未向服务器发出请求。';
  } catch {
    if (attempt !== revision) return;
    manual.value = true;
    message.value = '剪贴板不可用，请手动复制下方链接。';
    await nextTick();
    if (attempt === revision) manualField.value?.select();
  }
}

function download() {
  if (!confirmed.value || !directConfig.value) return;
  const { filename, content } = directConfig.value;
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
