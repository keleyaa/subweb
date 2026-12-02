<template>
  <header class="site-header">
    <nav class="site-header__inner" aria-label="主导航">
      <AppBrand />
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
  padding: 0 64px;
}

.site-header__inner {
  display: flex;
  width: 100%;
  max-width: 1440px;
  height: 64px;
  align-items: center;
  gap: 16px;
  margin: 0 auto;
}

@media (max-width: 1024px) {
  .site-header {
    padding: 0 32px;
  }
}

@media (max-width: 700px) {
  .site-header {
    padding: 0 20px;
  }

  .site-header__inner {
    height: 56px;
  }
}
</style>
