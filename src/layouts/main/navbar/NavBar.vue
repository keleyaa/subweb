<template>
  <header class="site-header">
    <nav class="site-header__inner" aria-label="主导航">
      <AppBrand />
      <span class="site-header__badge">自托管 · 零本地存储</span>
    </nav>
  </header>
</template>

<script>
import AppBrand from './AppBrand.vue';

export default {
  name: 'NavBar',
  components: { AppBrand },
};
</script>

<style scoped>
.site-header {
  width: 100%;
}

.site-header__inner {
  display: flex;
  width: 100%;
  max-width: 768px;
  height: 60px;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  margin: 0 auto;
  padding: 0 24px;
}

.site-header__badge {
  padding: 4px 9px;
  border: 1px solid var(--rule);
  border-radius: 999px;
  background: var(--surface);
  color: var(--ink-3);
  font: 500 11px/1.2 var(--sans);
  letter-spacing: 0.02em;
  white-space: nowrap;
}

@media (max-width: 700px) {
  .site-header__inner {
    height: 54px;
    padding: 0 16px;
  }

  .site-header__badge {
    display: none;
  }
}
</style>
