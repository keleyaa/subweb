<template>
  <main id="converter" class="studio-surface" aria-label="订阅转换">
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
.studio-surface {
  display: flex;
  flex: 1;
  min-height: 0;
  width: 100%;
  max-width: 768px;
  margin: 0 auto;
  padding: 0 24px;
}

@media (max-width: 700px) {
  .studio-surface {
    padding: 0 16px;
  }
}
</style>
