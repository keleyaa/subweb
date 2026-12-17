<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useId } from 'vue';

export interface SelectOption {
  value: string;
  label: string;
  muted?: boolean;
}

const props = defineProps<{
  id?: string;
  modelValue: string;
  options: SelectOption[];
  ariaLabel?: string;
  disabled?: boolean;
}>();

const emit = defineEmits<{
  'update:modelValue': [value: string];
}>();

const wrap = ref<HTMLElement | null>(null);
const trigger = ref<HTMLButtonElement | null>(null);
const listRef = ref<HTMLElement | null>(null);
const open = ref(false);
const activeIndex = ref(0);
const listId = `select-${useId()}-list`;

function optionId(index: number): string {
  return `${listId}-opt-${index}`;
}

const activeOptionId = computed(() =>
  open.value && props.options[activeIndex.value] ? optionId(activeIndex.value) : undefined,
);

const selectedOption = computed(
  () => props.options.find((o) => o.value === props.modelValue) ?? props.options[0],
);

function syncActiveToSelected(): void {
  const idx = props.options.findIndex((o) => o.value === props.modelValue);
  activeIndex.value = idx >= 0 ? idx : 0;
}

function scrollToActiveOption(): void {
  const id = activeOptionId.value;
  if (id) document.getElementById(id)?.scrollIntoView({ block: 'nearest' });
}

function toggle(): void {
  if (props.disabled) return;
  if (open.value) {
    close();
  } else {
    syncActiveToSelected();
    open.value = true;
    void nextTick(() => {
      listRef.value?.focus();
      scrollToActiveOption();
    });
  }
}

function close(restoreFocus = false): void {
  if (!open.value) return;
  open.value = false;
  if (restoreFocus) trigger.value?.focus();
}

function select(value: string): void {
  emit('update:modelValue', value);
  close(true);
}

function onTriggerKeydown(e: KeyboardEvent): void {
  if (props.disabled) return;
  if (e.key === 'ArrowDown' || e.key === 'ArrowUp' || e.key === 'Enter' || e.key === ' ') {
    e.preventDefault();
    if (!open.value) toggle();
  }
}

function onListKeydown(e: KeyboardEvent): void {
  if (e.key === 'Tab' || e.key === 'Escape') {
    // Let the browser handle Tab and Shift+Tab from the trigger before the list unmounts.
    if (e.key === 'Escape') e.preventDefault();
    close(true);
    return;
  }

  const count = props.options.length;
  if (!count) return;
  if (e.key === 'Enter' || e.key === ' ') {
    e.preventDefault();
    const item = props.options[activeIndex.value];
    if (item) select(item.value);
    return;
  }

  if (e.key === 'ArrowDown') {
    activeIndex.value = (activeIndex.value + 1) % count;
  } else if (e.key === 'ArrowUp') {
    activeIndex.value = (activeIndex.value - 1 + count) % count;
  } else if (e.key === 'Home') {
    activeIndex.value = 0;
  } else if (e.key === 'End') {
    activeIndex.value = count - 1;
  } else {
    return;
  }
  e.preventDefault();
  void nextTick(scrollToActiveOption);
}

function onPointerDown(e: PointerEvent): void {
  if (!open.value || !wrap.value) return;
  if (e.target instanceof Node && !wrap.value.contains(e.target)) {
    close(false);
  }
}

onMounted(() => {
  if (typeof document !== 'undefined') {
    document.addEventListener('pointerdown', onPointerDown);
  }
});

onBeforeUnmount(() => {
  if (typeof document !== 'undefined') {
    document.removeEventListener('pointerdown', onPointerDown);
  }
});
</script>

<template>
  <div ref="wrap" class="select-menu" :class="{ open }">
    <button
      :id="id"
      ref="trigger"
      type="button"
      class="select-trigger"
      role="combobox"
      aria-haspopup="listbox"
      :aria-expanded="open"
      :aria-controls="open ? listId : undefined"
      :aria-label="ariaLabel"
      :disabled="disabled"
      @click="toggle"
      @keydown="onTriggerKeydown"
    >
      <span class="select-value">{{ selectedOption?.label ?? '' }}</span>
      <svg class="select-chevron" :class="{ open }" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
        <path d="m6 9 6 6 6-6" />
      </svg>
    </button>

    <!-- The enter transform can leave the bottom option clipped by the viewport. -->
    <Transition name="dropdown" @after-enter="scrollToActiveOption">
      <div
        v-if="open"
        :id="listId"
        ref="listRef"
        class="select-popover"
        role="listbox"
        tabindex="-1"
        :aria-label="ariaLabel"
        :aria-activedescendant="activeOptionId"
        @keydown="onListKeydown"
      >
        <!-- Scrolling can fire mouseenter under a stationary pointer. -->
        <button
          v-for="(opt, idx) in options"
          :key="opt.value"
          :id="optionId(idx)"
          type="button"
          role="option"
          tabindex="-1"
          class="select-option"
          :class="{ selected: opt.value === modelValue, active: idx === activeIndex, muted: opt.muted }"
          :aria-selected="opt.value === modelValue"
          @mousemove="activeIndex = idx"
          @click="select(opt.value)"
        >
          <span class="select-option-label">{{ opt.label }}</span>
          <svg
            v-if="opt.value === modelValue"
            class="select-check"
            width="14"
            height="14"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="2.2"
            stroke-linecap="round"
            stroke-linejoin="round"
            aria-hidden="true"
          >
            <path d="M20 6 9 17l-5-5" />
          </svg>
        </button>
      </div>
    </Transition>
  </div>
</template>
