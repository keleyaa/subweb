<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import { renderQrSvg } from '../lib/qrcode';

const props = defineProps<{ text: string }>();
const emit = defineEmits<{ close: [] }>();
const closeButton = ref<HTMLButtonElement | null>(null);
let previousFocus: HTMLElement | null = null;
// Pure local SVG: the subscription URL never leaves the browser.
const svg = computed(() => {
  try {
    return renderQrSvg(props.text);
  } catch {
    return '';
  }
});

function onKeyDown(e: KeyboardEvent): void {
  if (e.key === 'Escape') {
    e.preventDefault();
    emit('close');
  } else if (e.key === 'Tab') {
    // The close button is the only focusable control in the dialog.
    e.preventDefault();
    closeButton.value?.focus();
  }
}

onMounted(() => {
  previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
  window.addEventListener('keydown', onKeyDown);
  closeButton.value?.focus();
});
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKeyDown);
  if (previousFocus?.isConnected) previousFocus.focus();
});
</script>

<template>
  <div class="modal" role="dialog" aria-modal="true" aria-label="二维码" @click.self="emit('close')">
    <div class="modal-card">
      <div class="modal-head">
        <h2 class="modal-title">扫码导入订阅</h2>
        <button ref="closeButton" class="icon-btn" type="button" aria-label="关闭二维码弹窗" @click="emit('close')">
          <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="M18 6 6 18" />
            <path d="m6 6 12 12" />
          </svg>
        </button>
      </div>

      <div v-if="svg" class="qr-frame">
        <div class="qr" v-html="svg" />
      </div>
      <p v-else class="alert error">链接过长，无法生成二维码。</p>

      <p class="modal-foot">二维码在本地离线生成，订阅链接不会离开浏览器</p>
    </div>
  </div>
</template>
