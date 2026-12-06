<template>
  <a href="/" data-hint="返回转换首页。" class="app-brand-link" aria-label="Subconverter，返回首页">
    subconverter<span class="app-brand-sub">订阅转换</span>
  </a>
</template>

<style scoped>
.app-brand-link {
  display: inline-flex;
  align-items: baseline;
  gap: 10px;
  color: var(--ink);
  font: 400 24px/1 var(--display);
  letter-spacing: 0;
  text-decoration: none;
}

.app-brand-sub {
  color: var(--ink-3);
  font: 400 13px/1 var(--sans);
}

.app-brand-link:focus-visible {
  outline: 3px solid var(--focus);
  outline-offset: 4px;
}

@media (max-width: 700px) {
  .app-brand-link {
    font-size: 22px;
  }

  .app-brand-sub {
    font-size: 12px;
  }
}
</style>
