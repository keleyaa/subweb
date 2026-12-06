<template>
  <footer class="footer-bar">
    <span class="footer-bar__privacy">订阅与结果只经过你的服务器。</span>
    <a
      v-if="githubItem && repositoryLabel"
      class="footer-bar__repo" data-hint="在新窗口查看项目源码。"
      :href="githubItem.link"
      target="_blank"
      rel="noopener noreferrer"
      aria-label="在新窗口打开 GitHub 项目"
    >
      {{ repositoryLabel }}
    </a>
    <span class="footer-bar__shortcut">⌘ / Ctrl + Enter</span>
  </footer>
</template>

<script>
import { getGithubMenuItem, getGithubRepositoryLabel } from '@/features/site/github';

export default {
  name: 'FooterBar',
  data() {
    return {
      menuItems: Array.isArray(window.config?.menuItem) ? window.config.menuItem : [],
    };
  },
  computed: {
    githubItem() {
      return getGithubMenuItem(this.menuItems);
    },
    repositoryLabel() {
      return getGithubRepositoryLabel(this.githubItem);
    },
  },
};
</script>

<style scoped>
.footer-bar {
  display: flex;
  width: 100%;
  max-width: 1440px;
  align-items: center;
  gap: 18px;
  margin: 0 auto;
  padding: 0 64px 18px;
  color: var(--ink-3);
  font-size: 12px;
}

.footer-bar__repo {
  color: var(--ink-2);
  text-decoration: none;
}

.footer-bar__repo:hover {
  color: var(--ink);
  text-decoration: underline;
  text-underline-offset: 4px;
}

.footer-bar__shortcut {
  margin-left: auto;
  color: var(--ink-3);
  font: 12px/1 var(--mono);
  font-variant-numeric: tabular-nums;
}

.footer-bar__repo:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: 3px;
}

@media (max-width: 1024px) {
  .footer-bar {
    padding: 0 32px 16px;
  }
}

@media (max-width: 700px) {
  .footer-bar {
    padding: 0 20px 14px;
    font-size: 11px;
  }

  .footer-bar__repo {
    display: none;
  }

  .footer-bar__shortcut {
    margin-left: auto;
    font-size: 11px;
  }
}
</style>
