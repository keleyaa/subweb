<template>
  <details v-if="report" class="inspection-details" open>
    <summary data-hint="查看来源格式、节点及配置保留情况。">体检结果</summary>
    <p v-if="report.outputParsed">
      输出：{{ report.format }}<template v-if="report.nodes !== null">，内联节点 {{ report.nodes }} 个</template>。
      <template v-if="report.deferred">远程节点未展开，数量和字段可能不完整。</template>
    </p>
    <p v-else>未识别到可检查的转换输出。请核对来源与客户端格式。</p>
    <ul aria-label="订阅来源">
      <li v-for="source in report.sources" :key="source.number">
        来源 {{ source.number }}：{{ source.status }}<template v-if="source.format">，{{ source.format }}</template><template v-if="source.nodes !== null">，内联节点 {{ source.nodes }} 个</template><template v-if="source.deferred">，有未展开的引用</template>
      </li>
    </ul>
    <p v-if="report.sources.some((source) => !source.parsed)">来源检查不完整，不代表所有来源均转换成功。</p>
    <p>原配置对照：DNS {{ report.comparison[0] }} · ECH {{ report.comparison[1] }} · 规则 {{ report.comparison[2] }}</p>
    <p v-if="report.missingNodes !== null">
      未匹配到同协议、地址和端口的源节点条目：{{ report.missingNodes }} 个。
      <template v-if="report.missingNodes > 0">这也可能是节点筛选、去重或目标格式不支持部分节点造成的。</template>
    </p>
    <p v-if="report.sources.some((source) => source.readFailed) || report.missingNodes > 0">
      请先在客户端直接更新原链接。如果原链接能正常更新，但服务端转换失败或节点不对，服务商可能不支持第三方订阅转换，或限制云服务器 IP 拉取订阅。体检无法确认是否有此限制；可直接使用原链接，或向服务商索取适用于该客户端的订阅。
    </p>
    <p v-if="report.sources.length === 1">来源到期：{{ expiryLabel }}</p>
    <p v-if="report.traffic">来源流量：已用 {{ formatBytes(report.traffic.used) }} / {{ formatBytes(report.traffic.total) }}。</p>
    <p>这是静态配置检查，不代表客户端已导入成功或节点已连通。</p>
    <button v-if="canCopyOriginal" type="button" class="textbtn" data-hint="复制原始地址，而非转换链接。" @click="$emit('copy-original')">复制原始订阅链接</button>
  </details>
</template>

<script setup>
import { computed } from 'vue';

const props = defineProps({ report: { type: Object, default: null }, canCopyOriginal: Boolean });
defineEmits(['copy-original']);
const formatBytes = (bytes) => bytes < 1024 * 1024 ? `${bytes.toLocaleString()} B` : `${(bytes / (1024 ** 3)).toLocaleString(undefined, { maximumFractionDigits: 3 })} GiB`;
const expiryLabel = computed(() => props.report?.expiresAt ? new Date(props.report.expiresAt * 1000).toLocaleString() : '未知');
</script>
