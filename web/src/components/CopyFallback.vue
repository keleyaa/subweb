<script setup lang="ts">
import { onMounted, ref, watch } from 'vue';

export type CopyAttempt = { text: string };
const props = defineProps<{ id: string; attempt: CopyAttempt }>();
defineEmits<{ hide: [] }>();
const input = ref<HTMLTextAreaElement | null>(null);

function selectText() {
  input.value?.focus();
  input.value?.select();
}

onMounted(selectText);
// A synchronous failure can reuse the same textarea even for identical text.
watch(() => props.attempt, selectText, { flush: 'post' });
</script>

<template>
  <div class="copy-fallback">
    <p class="alert error" role="alert">复制失败，请从下方手动复制。</p>
    <div class="pane-head" style="margin-bottom: 0">
      <label class="field-label" :for="id">待复制内容（含敏感凭证，请妥善保管）</label>
      <button class="text-btn" type="button" @click="$emit('hide')">隐藏</button>
    </div>
    <textarea
      :id="id"
      ref="input"
      :value="attempt.text"
      readonly
      rows="3"
      @focus="input?.select()"
    />
  </div>
</template>
