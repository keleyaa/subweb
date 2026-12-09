<template>
  <a href="/" data-hint="返回转换首页。" class="app-brand-link" aria-label="Subconverter，返回首页">
    <span class="app-brand-mark" aria-hidden="true">S</span>
    <span class="app-brand-name">subconverter</span>
    <span class="app-brand-sub">订阅转换</span>
  </a>
</template>

<style scoped>
.app-brand-link {
  display: inline-flex;
  align-items: center;
  gap: 9px;
  border-radius: 8px;
  color: var(--ink);
  text-decoration: none;
}

.app-brand-mark {
  display: inline-grid;
  width: 24px;
  height: 24px;
  place-items: center;
  border: 1px solid var(--control-border);
  border-radius: 7px;
  background: var(--surface-elevated);
  color: var(--ink);
  font: 600 12px/1 var(--mono);
}

.app-brand-name {
  color: var(--ink);
  font: 600 15px/1 var(--sans);
  letter-spacing: -0.01em;
}

.app-brand-sub {
  color: var(--ink-3);
  font: 400 12px/1 var(--sans);
}

.app-brand-link:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: 4px;
}

@media (max-width: 700px) {
  .app-brand-name {
    font-size: 14px;
  }
}
</style>
