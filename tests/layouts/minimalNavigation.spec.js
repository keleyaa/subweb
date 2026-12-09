import { describe, expect, it } from 'vitest';
import { readFile, stat } from 'node:fs/promises';

const appBrandUrl = new URL('../../src/layouts/main/navbar/AppBrand.vue', import.meta.url);
const navBarUrl = new URL('../../src/layouts/main/navbar/NavBar.vue', import.meta.url);
const removedNavMenuUrl = new URL('../../src/layouts/main/navbar/NavMenu.vue', import.meta.url);
const removedNavigationUrl = new URL('../../src/layouts/main/navbar/navigation.js', import.meta.url);

const forbidden = (...parts) => parts.join('');

describe('command navigation', () => {
  it('renders the graphite studio subconverter brand without runtime configuration', async () => {
    const source = await readFile(appBrandUrl, 'utf8');

    const link = source.match(/<a\b[^>]*>/)?.[0];
    expect(link).toContain('href="/"');
    expect(link).toContain('class="app-brand-link"');
    expect(link).toContain('aria-label="Subconverter，返回首页"');
    expect(source).toContain('class="app-brand-mark"');
    expect(source).toContain('subconverter');
    expect(source).toContain('<span class="app-brand-sub">订阅转换</span>');
    expect(source).not.toContain('siteName');
    expect(source).not.toContain('window.config');
    expect(source).toMatch(/\.app-brand-link:focus-visible\s*\{[^}]*outline:\s*2px solid var\(--focus\)\s*;/);
    expect(source).toMatch(/\.app-brand-link:focus-visible\s*\{[^}]*outline-offset:\s*4px\s*;/);
  });

  it('keeps the header to the brand and privacy badge on a centered 768px shell', async () => {
    const source = await readFile(navBarUrl, 'utf8');

    expect(source).toContain('<header class="site-header">');
    expect(source).toContain('<nav class="site-header__inner" aria-label="主导航">');
    expect(source).toContain('<AppBrand />');
    expect(source).toContain('自托管 · 零本地存储');
    expect(source).not.toContain('<ThemeToggle />');
    expect(source).not.toContain('NavMenu');
    expect(source).not.toContain('github');
    expect(source).not.toContain('href="#converter"');
    expect(source).toMatch(/\.site-header__inner\s*\{[^}]*max-width:\s*768px\s*;/);
    expect(source).toMatch(/\.site-header__inner\s*\{[^}]*height:\s*60px\s*;/);
    expect(source).not.toMatch(/position:\s*sticky|backdrop-filter|box-shadow|border-radius:\s*20px/);
  });

  it('removes the superseded top-menu component and navigation helper', async () => {
    await expect(stat(removedNavMenuUrl)).rejects.toMatchObject({ code: 'ENOENT' });
    await expect(stat(removedNavigationUrl)).rejects.toMatchObject({ code: 'ENOENT' });
  });

  it('does not restore legacy navigation controls', async () => {
    const source = await readFile(navBarUrl, 'utf8');

    for (const token of [
      forbidden('mobile-menu-', 'toggle'),
      forbidden('landing-nav-', 'menu'),
      forbidden('landing-menu-', 'overlay'),
      forbidden('navbar-', 'toggler'),
      ':' + forbidden('in', 'ert'),
      forbidden('aria-', 'expanded'),
      '@keydown.' + 'esc',
      forbidden('@element-plus/', 'icons-vue'),
      forbidden('style', 'Facade'),
    ]) {
      expect(source).not.toContain(token);
    }
  });
});
