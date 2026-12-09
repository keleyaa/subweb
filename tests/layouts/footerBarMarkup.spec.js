import { describe, expect, it } from 'vitest';
import { readFile } from 'node:fs/promises';

const footerBarUrl = new URL('../../src/layouts/main/footer/FooterBar.vue', import.meta.url);

describe('FooterBar source contract', () => {
  it('renders a compact native footer and keeps the repository link safe', async () => {
    const source = await readFile(footerBarUrl, 'utf8');

    expect(source).toContain('<footer class="footer-bar">');
    expect(source).toContain('订阅与结果只经过你的服务器。');
    expect(source).toContain('<a');
    expect(source).toContain('v-if="githubItem && repositoryLabel"');
    expect(source).toContain(':href="githubItem.link"');
    expect(source).toContain('target="_blank"');
    expect(source).toContain('rel="noopener noreferrer"');
    expect(source).toContain('aria-label="在新窗口打开 GitHub 项目"');
    expect(source).toContain('{{ repositoryLabel }}');
    expect(source).toContain('⌘ / Ctrl + Enter');
    expect(source).toContain("import { getGithubMenuItem, getGithubRepositoryLabel } from '@/features/site/github';");
    expect(source).toContain('menuItems: Array.isArray(window.config?.menuItem) ? window.config.menuItem : []');
    expect(source).toMatch(/\.footer-bar\s*\{[^}]*max-width:\s*768px\s*;/);
    expect(source).toMatch(/\.footer-bar\s*\{[^}]*padding:\s*16px 24px 20px\s*;/);
    expect(source).toContain('var(--ink-3)');
    expect(source).toContain('var(--ink-2)');
  });
});
