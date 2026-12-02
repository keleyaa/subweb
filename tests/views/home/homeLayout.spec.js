import { describe, expect, it } from 'vitest';
import { readFile } from 'node:fs/promises';

const sourceUrl = new URL('../../../src/views/home/HomeView.vue', import.meta.url);
const baseCssUrl = new URL('../../../src/styles/base.css', import.meta.url);

const forbiddenTokens = ['landing-hero', 'hero-animation-img', 'landingHero', 'linear-gradient', 'radial-gradient'];

describe('home sentence surface', () => {
  it('renders one sentence surface around the converter', async () => {
    const source = await readFile(sourceUrl, 'utf8');

    expect(source).toContain('<main id="converter" class="sentence-surface" aria-label="订阅转换">');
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

  it('uses a full-width, bounded sentence surface', async () => {
    const source = await readFile(sourceUrl, 'utf8');

    expect(source).toMatch(/\.sentence-surface\s*\{[^}]*display:\s*flex\s*;/);
    expect(source).toMatch(/\.sentence-surface\s*\{[^}]*max-width:\s*1440px\s*;/);
    expect(source).toMatch(/\.sentence-surface\s*\{[^}]*padding:\s*0 64px\s*;/);
    expect(source).toContain('@media (max-width: 700px)');
  });

  it('defines one fixed dark editorial palette without gradient surfaces', async () => {
    const source = await readFile(baseCssUrl, 'utf8');

    expect(source).toContain("html[data-theme='dark']");
    expect(source).not.toContain("html[data-theme='light']");
    expect(source).toContain('--bg:');
    expect(source).toContain('--ink:');
    expect(source).toContain('--lime:');
    expect(source).toContain('--focus:');
    expect(source).toContain("font-family: 'Smiley Sans'");
    expect(source).not.toContain('linear-gradient');
    expect(source).not.toContain('radial-gradient');
  });
});
