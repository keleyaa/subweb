<template>
  <main id="converter" class="sentence-surface" aria-label="订阅转换">
    <SubTable />
  </main>
</template>

<script>
import SubTable from './SubTable.vue';

export default {
  name: 'HomeView',
  components: {
    SubTable,
  },
};
</script>

<style scoped>
.sentence-surface {
  display: flex;
  flex: 1;
  min-height: 0;
  width: 100%;
  max-width: 1440px;
  margin: 0 auto;
  padding: 0 64px;
}

@media (max-width: 1024px) {
  .sentence-surface {
    padding: 0 32px;
  }
}

@media (max-width: 700px) {
  .sentence-surface {
    padding: 0 20px;
  }
}
</style>
