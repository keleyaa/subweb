import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

const readSource = (relativePath) =>
  readFileSync(new URL(relativePath, import.meta.url), 'utf8');

const DRAWER_FILES = [
  ['DirectImport.vue', '../../../src/features/conversion/DirectImport.vue', 'direct-import'],
  ['LocalConfig.vue', '../../../src/features/conversion/LocalConfig.vue', 'local-config'],
  [
    'ManagedSubscriptions.vue',
    '../../../src/features/short-link/ManagedSubscriptions.vue',
    'managed-links',
  ],
];

const FORBIDDEN_CSS_PATTERNS = [
  /1px\s+solid\s+currentColor/i,
  /linear-gradient\s*\(/i,
  /radial-gradient\s*\(/i,
  /backdrop-filter\s*:/i,
  /transition\s*:[^;]*\ball\b/i,
];

describe('toolbox drawers graphite accordion contract', () => {
  it.each(DRAWER_FILES)(
    '%s uses the unified .tool-drawer accordion shell and responsive padding without nested box borders',
    (_name, path, specificClass) => {
      const source = readSource(path);

      expect(source).toMatch(
        new RegExp(`<details\\b[^>]*class="${specificClass} tool-drawer"`),
      );
      expect(source).not.toContain('inspection-details');
      expect(source).toContain('<div class="drawer-body">');
      expect(source).toMatch(/\.tool-drawer\s+summary\s*\{[^}]*min-height:\s*46px;/s);
      expect(source).toMatch(/\.tool-drawer\s+summary\s*\{[^}]*padding:\s*0 20px;/s);
      expect(source).toMatch(/\.tool-drawer\s+summary\s*\{[^}]*list-style:\s*none;/s);
      expect(source).toContain('::-webkit-details-marker');
      expect(source).toContain('.tool-drawer summary::after');
      expect(source).toContain('.tool-drawer summary:focus-visible');
      expect(source).toMatch(/\.tool-drawer\s+\.drawer-body\s*\{[^}]*padding:\s*4px 20px 18px;/s);
      expect(source).toContain('@media (hover: hover) and (pointer: fine)');
      expect(source).toMatch(
        /@media\s*\(max-width:\s*700px\)\s*\{[\s\S]*?\.tool-drawer\s+summary\s*\{[^}]*padding:\s*0 16px;/,
      );

      for (const pattern of FORBIDDEN_CSS_PATTERNS) {
        expect(source).not.toMatch(pattern);
      }
    },
  );

  it('styles LocalConfig and ManagedSubscriptions inputs, selects, and file buttons with dark inset slots', () => {
    const localConfig = readSource('../../../src/features/conversion/LocalConfig.vue');
    const managed = readSource('../../../src/features/short-link/ManagedSubscriptions.vue');

    for (const source of [localConfig, managed]) {
      expect(source).toContain('background: var(--surface-inset);');
      expect(source).toContain('border: 1px solid var(--control-border);');
      expect(source).toContain('border-radius: 8px;');
      expect(source).toContain('border-color: var(--focus);');
      expect(source).toContain('color-mix(in srgb, var(--focus) 28%, transparent)');
    }

    expect(localConfig).toContain('::file-selector-button');
    expect(localConfig).toContain('accept=".yaml,.yml"');
    expect(managed).toContain('for="managed-admin"');
    expect(managed).toContain('id="managed-admin"');
    expect(managed).toContain('for="managed-owner"');
    expect(managed).toContain('id="managed-owner"');
  });

  it('preserves accessible 44px touch targets for checkboxes inside DirectImport and ManagedSubscriptions', () => {
    const directImport = readSource('../../../src/features/conversion/DirectImport.vue');
    const managed = readSource('../../../src/features/short-link/ManagedSubscriptions.vue');

    for (const source of [directImport, managed]) {
      expect(source).toMatch(/\.tool-drawer\s+\.check\s*\{[^}]*min-height:\s*44px;/s);
      expect(source).toContain('accent-color: var(--stamp);');
    }
  });
});

describe('InspectionResult and TurnstileChallenge 10px graphite surface contract', () => {
  it('styles InspectionResult as a clean 10px graphite card with clear summary and source list spacing', () => {
    const source = readSource('../../../src/features/conversion/InspectionResult.vue');

    expect(source).toContain('<details v-if="report" class="inspection-details" open>');
    expect(source).toContain('<ul aria-label="订阅来源">');
    expect(source).toMatch(/\.inspection-details\s*\{[^}]*border:\s*1px solid var\(--rule-strong\);/s);
    expect(source).toMatch(/\.inspection-details\s*\{[^}]*border-radius:\s*10px;/s);
    expect(source).toMatch(/\.inspection-details\s*\{[^}]*background:\s*var\(--surface\);/s);
    expect(source).toMatch(/\.inspection-details\s*\{[^}]*padding:\s*12px 14px;/s);
    expect(source).toMatch(/\.inspection-details\s+summary\s*\{[^}]*font-weight:\s*600;/s);
    expect(source).toMatch(/\.inspection-details\s+summary\s*\{[^}]*color:\s*var\(--ink\);/s);
    expect(source).toMatch(/\.inspection-details\s+ul\s*\{/s);

    for (const pattern of FORBIDDEN_CSS_PATTERNS) {
      expect(source).not.toMatch(pattern);
    }
  });

  it('aligns TurnstileChallenge with the 10px graphite card surface while preserving warning text and host height', () => {
    const source = readSource('../../../src/components/turnstile/TurnstileChallenge.vue');

    expect(source).toMatch(/\.turnstile-challenge\s*\{[^}]*border:\s*1px solid var\(--rule-strong\);/s);
    expect(source).toMatch(/\.turnstile-challenge\s*\{[^}]*border-radius:\s*10px;/s);
    expect(source).toMatch(/\.turnstile-challenge\s*\{[^}]*background:\s*var\(--surface\);/s);
    expect(source).toMatch(/\.turnstile-challenge\s*\{[^}]*padding:\s*12px 14px;/s);
    expect(source).not.toContain('border-radius: 14px');
    expect(source).not.toContain('var(--surface-control)');
    expect(source).toContain('color: var(--warning);');
    expect(source).toMatch(/\.turnstile-host\s*\{[^}]*min-height:\s*65px;/s);

    for (const pattern of FORBIDDEN_CSS_PATTERNS) {
      expect(source).not.toMatch(pattern);
    }
  });
});

describe('SubTable and subTableModern minor cleanup contract', () => {
  it('removes unused data-editing binding, dead :empty selector, and upgrades keyboard focus selectors', () => {
    const subTable = readSource('../../../src/views/home/SubTable.vue');
    const css = readSource('../../../src/views/home/subTableModern.css');

    expect(subTable).not.toContain(':data-editing=');
    expect(subTable).toContain(':data-instant="instantAction"');

    expect(css).not.toContain('.toolbox-card:empty');
    expect(css).not.toContain('.opt:focus-within');
    expect(css).toContain('.opt:has(input:focus-visible)');
    expect(css).toContain('.check-compact input:focus-visible');
    expect(css).toMatch(/\.toolbox-card[\s\S]*?\.tool-drawer\s*\+\s*\.tool-drawer\s*\{[^}]*border-top:\s*1px solid var\(--rule\);/s);
    expect(css).toMatch(/\.inspection-details\s*\{[^}]*padding:\s*12px 14px;/s);

    for (const pattern of FORBIDDEN_CSS_PATTERNS) {
      expect(css).not.toMatch(pattern);
    }
  });
});
