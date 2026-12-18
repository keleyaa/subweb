<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue';

const props = defineProps<{ siteKey: string }>();
const emit = defineEmits<{ token: [value: string]; loadFailed: [value: boolean] }>();
const box = ref<HTMLElement | null>(null);
const loadFailed = ref(false);
watch(loadFailed, (failed) => emit('loadFailed', failed), { flush: 'sync', immediate: true });
let widget: string | undefined;
let script: HTMLScriptElement | null = null;
let loadTimer: number | undefined;
let disposed = false;
let generation = 0;
let widgetGeneration = 0;

const SCRIPT_ID = 'cf-turnstile-api';

function mount(): void {
  if (disposed || !box.value || !window.turnstile || widget) return;
  const currentGeneration = ++generation;
  widgetGeneration = currentGeneration;
  try {
    const rendered = window.turnstile.render(box.value, {
      sitekey: props.siteKey,
      theme: 'dark',
      retry: 'never',
      callback: (t) => { if (!disposed && generation === currentGeneration) emit('token', t); },
      'expired-callback': () => { if (!disposed && generation === currentGeneration) emit('token', ''); },
      'error-callback': () => {
        if (!disposed && generation === currentGeneration) {
          generation++;
          if (window.turnstile?.remove) removeWidget();
          emit('token', '');
          loadFailed.value = true;
        }
      },
    });
    if (generation !== currentGeneration) {
      if (rendered && window.turnstile.remove) { try { window.turnstile.remove(rendered); } catch { box.value?.replaceChildren(); } }
      else box.value?.replaceChildren();
      return;
    }
    if (!rendered) {
      box.value?.replaceChildren();
      generation++;
      emit('token', '');
      loadFailed.value = true;
      return;
    }
    widget = rendered;
    loadFailed.value = false;
  } catch {
    generation++;
    emit('token', '');
    loadFailed.value = true;
  }
}

function detachScript(): void {
  window.clearTimeout(loadTimer);
  loadTimer = undefined;
  script?.removeEventListener('load', onScriptLoad);
  script?.removeEventListener('error', onScriptError);
  script = null;
}

function onScriptLoad(): void {
  if (script) delete script.dataset.turnstileLoading;
  if (!window.turnstile) script?.remove();
  detachScript();
  if (window.turnstile) mount();
  else loadFailed.value = true;
}

function onScriptError(): void {
  script?.remove();
  detachScript();
  if (!disposed) loadFailed.value = true;
}

function removeWidget(): void {
  if (widget === undefined) return;
  generation++;
  const old = widget;
  widget = undefined;
  try {
    if (window.turnstile?.remove) window.turnstile.remove(old);
    else box.value?.replaceChildren();
  } catch {
    // The SDK may already have discarded the handle. Never reuse it.
    box.value?.replaceChildren();
  }
}

function load(): void {
  if (disposed) return;
  detachScript();
  loadFailed.value = false;
  if (window.turnstile) {
    if (widget !== undefined) {
      if (window.turnstile.remove) {
        removeWidget();
      } else if (window.turnstile.reset) {
        try {
          generation = widgetGeneration;
          window.turnstile.reset(widget);
        } catch {
          generation++;
          emit('token', '');
          loadFailed.value = true;
        }
        return;
      } else {
        loadFailed.value = true;
        return;
      }
    }
    mount();
    return;
  }
  if (widget !== undefined) removeWidget();
  // Only join a pending request we started. Events on an already settled
  // script will not fire again if the API is still unavailable.
  let existing = document.getElementById(SCRIPT_ID) as HTMLScriptElement | null;
  if (existing && existing.dataset.turnstileLoading !== 'true') {
    existing.remove();
    existing = null;
  }
  script = existing ?? document.createElement('script');
  script.addEventListener('load', onScriptLoad, { once: true });
  script.addEventListener('error', onScriptError, { once: true });
  loadTimer = window.setTimeout(onScriptError, 15000);
  if (!existing) {
    script.id = SCRIPT_ID;
    script.dataset.turnstileLoading = 'true';
    script.src = 'https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit';
    script.async = true;
    document.head.appendChild(script);
  }
}

function reset(): void {
  emit('token', '');
  load();
}

defineExpose({ reset });

onMounted(load);

onBeforeUnmount(() => {
  disposed = true;
  generation++;
  if (!window.turnstile) script?.remove();
  detachScript();
  emit('token', '');
  removeWidget();
});
</script>

<template>
  <div ref="box" class="turnstile" />
  <div v-if="loadFailed" class="turnstile-err" role="alert">
    <span class="error">人机验证加载失败，请重试。</span>
    <button class="btn" type="button" @click="load">重新加载</button>
  </div>
</template>
