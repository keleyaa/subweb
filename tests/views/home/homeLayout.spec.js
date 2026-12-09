import { describe, expect, it } from 'vitest';
import { readFile } from 'node:fs/promises';

const sourceUrl = new URL('../../../src/views/home/HomeView.vue', import.meta.url);
const baseCssUrl = new URL('../../../src/styles/base.css', import.meta.url);

const forbiddenTokens = ['landing-hero', 'hero-animation-img', 'landingHero', 'linear-gradient', 'radial-gradient'];

describe('home studio surface', () => {
  it('renders one studio surface around the converter', async () => {
    const source = await readFile(sourceUrl, 'utf8');

    expect(source).toContain('<main id="converter" class="studio-surface" aria-label="订阅转换">');
    expect(source).toContain('<SubTable />');
    expect(source.match(/<SubTable/g)).toHaveLength(1);
    expect(source).not.toContain('command-card');
    expect(source).not.toContain('Online subscription conversion');
  });

  it('removes landing and gradient presentation patterns', async () => {
    const source = await readFile(sourceUrl, 'utf8');

    forbiddenTokens.forEach((token) => {
      expect(source).not.toContain(token);
    });
  });

  it('uses a centered 768px studio surface shell', async () => {
    const source = await readFile(sourceUrl, 'utf8');

    expect(source).toMatch(/\.studio-surface\s*\{[^}]*display:\s*flex\s*;/);
    expect(source).toMatch(/\.studio-surface\s*\{[^}]*max-width:\s*768px\s*;/);
    expect(source).toMatch(/\.studio-surface\s*\{[^}]*padding:\s*0 24px\s*;/);
    expect(source).toContain('@media (max-width: 700px)');
  });

  it('defines one fixed graphite dark studio palette without gradient surfaces', async () => {
    const source = await readFile(baseCssUrl, 'utf8');

    expect(source).toContain("html[data-theme='dark']");
    expect(source).not.toContain("html[data-theme='light']");
    expect(source).toContain('--bg: #0a0b0e;');
    expect(source).toContain('--surface: #13151b;');
    expect(source).toContain('--surface-elevated: #181b23;');
    expect(source).toContain('--surface-inset: #0c0e12;');
    expect(source).toContain('--ink: #f3f4f6;');
    expect(source).toContain('--focus: #7cc7ff;');
    expect(source).toContain('--control-border:');
    expect(source).not.toContain('Smiley Sans');
    expect(source).not.toContain('linear-gradient');
    expect(source).not.toContain('radial-gradient');
  });
});
