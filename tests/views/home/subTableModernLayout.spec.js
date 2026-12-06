import { existsSync, readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';

const componentPath = fileURLToPath(new URL('../../../src/views/home/SubTable.vue', import.meta.url));
const stylesheetPath = fileURLToPath(new URL('../../../src/views/home/subTableModern.css', import.meta.url));

describe('SubTable sentence editor', () => {
  it('renders one editable sentence around the poster form', () => {
    const source = readFileSync(componentPath, 'utf8');

    expect(source).toMatch(/<form[\s\S]*?class="poster"/);
    expect(source).toContain('class="sentence"');
    expect(source).toContain('id="conversion-title"');
    expect(source).toContain('class="tk"');
    expect(source).toContain('class="fw"');
    expect(source).toContain('class="stop"');
    expect(source).toContain('class="editor"');
    expect(source).toContain('class="colophon"');
    expect(source).toContain('class="key primary-action-button"');
    expect(source).toContain('class="cap"');
    expect(source).toContain('subscriptionActionLabel');
  });

  it('keeps one editor region with anchored controls instead of a stacked form', () => {
    const source = readFileSync(componentPath, 'utf8');

    expect(source).toMatch(/<section v-if="activeEditor" id="editor" class="editor" aria-label="编辑区">/);
    expect(source).not.toContain('class="configuration-section"');
    expect(source).not.toContain('class="advanced-config"');
    expect(source).not.toContain('class="base-config-grid"');
  });

  it('preserves every editable field identifier contract', () => {
    const source = readFileSync(componentPath, 'utf8');
    const ids = [
      'subscription-urls',
      'manual-remote-config',
      'manual-api-url',
      'more-config-include',
      'more-config-exclude',
      'emoji',
      'udp',
      'sort',
      'scv',
      'nodelist',
      'converted-sub-url',
      'short-url-result',
    ];
    const wrappedCheckboxIds = new Set(['emoji', 'udp', 'sort', 'scv', 'nodelist']);

    for (const id of ids) {
      expect(source).toContain(`id="${id}"`);
      if (!wrappedCheckboxIds.has(id)) {
        expect(source).toContain(`for="${id}"`);
      }
    }
  });

  it('uses each checkbox label as the complete touch target', () => {
    const source = readFileSync(componentPath, 'utf8');
    const stylesheet = existsSync(stylesheetPath) ? readFileSync(stylesheetPath, 'utf8') : '';
    const checkboxFields = source.match(/<label\b[^>]*\sclass="check"[^>]*>[\s\S]*?<\/label>/g) ?? [];
    const expectedCheckboxes = [
      ['emoji', 'Emoji'],
      ['udp', '开启 UDP'],
      ['sort', '排序节点'],
      ['scv', '关闭证书检查'],
      ['nodelist', 'Node List'],
    ];

    expect(checkboxFields.length).toBeGreaterThanOrEqual(expectedCheckboxes.length);
    for (const [id, text] of expectedCheckboxes) {
      const field = checkboxFields.find((candidate) => candidate.includes(`id="${id}"`));
      expect(field).toContain(`<span>${text}</span>`);
      expect(field).toContain('type="checkbox"');
    }
    expect(stylesheet).toMatch(/\.check\s*\{[\s\S]*?min-height:\s*44px/);
    expect(stylesheet).toMatch(/\.check\s*\{[\s\S]*?cursor:\s*pointer/);
  });

  it('uses one stateful action for the subscription and one for the short link', () => {
    const source = readFileSync(componentPath, 'utf8');

    expect(source).toContain('type="submit"');
    expect(source).toContain('@submit.prevent="handleSubscriptionAction"');
    expect(source).toContain('@click="handleShortUrlAction"');
    expect(source).toContain('{{ shortActionLabel }}');
    expect(source).toContain(':disabled="isGeneratingShortUrl || isShortCopying || shortRateLimitSeconds > 0"');
    expect(source).toContain('请等待 ${this.shortRateLimitSeconds} 秒');
    expect(source).toContain('clearShortRateLimit()');
    expect(source).toContain('createShortLinkWorkflow({');
    expect(source).toContain('<TurnstileChallenge');
    expect(source).toContain('v-if="shortLinksEnabled"');
  });

  it('guards short-link responses with the input captured when the request began', () => {
    const source = readFileSync(componentPath, 'utf8');
    const shortUrlMethod = source.slice(
      source.indexOf('async getShortUrl(challengeToken)'),
      source.indexOf('retryShortLink(token)'),
    );

    expect(shortUrlMethod).toContain('const requestConversionKey = this.result.conversionKey;');
    expect(shortUrlMethod).toContain('isCurrent: (conversionKey) => matchesConversionInput');
    expect(shortUrlMethod).toContain("if (outcome.kind === 'stale') return;");
    expect(shortUrlMethod).toContain('this.result.shortUrl = outcome.result.shortUrl;');
    expect(shortUrlMethod).toContain('this.result.shortUrlConversionKey = requestConversionKey;');
  });

  it('copies the original link while masking the displayed token', () => {
    const source = readFileSync(componentPath, 'utf8');

    expect(source).toContain('function maskToken(url)');
    expect(source).toContain('displayLink');
    expect(source).toContain('displaySourceUrl');
    expect(source).toContain('copyResult(this.result.subUrl, \'subscription\')');
    expect(source).not.toContain('copyResult(this.maskedSubUrl');
  });

  it('does not report generated links as copied before a copy operation succeeds', () => {
    const source = readFileSync(componentPath, 'utf8');

    expect(source).toContain('链接已生成，请手动复制');
    expect(source).not.toContain('转换链接已生成并复制');
  });

  it('opens and closes the editor without replacing the sentence with a modal', () => {
    const source = readFileSync(componentPath, 'utf8');
    const stylesheet = existsSync(stylesheetPath) ? readFileSync(stylesheetPath, 'utf8') : '';

    expect(source).toContain('openEditor');
    expect(source).toContain('closeEditor');
    expect(source).not.toContain('role="dialog"');
    expect(source).not.toContain('aria-modal');
    expect(stylesheet).toContain('@starting-style');
    expect(stylesheet).toContain('@media (prefers-reduced-motion: reduce)');
  });
});

describe('SubTable poster surface constraints', () => {
  it('uses the editorial poster structure without nested cards or gradients', () => {
    const source = existsSync(stylesheetPath) ? readFileSync(stylesheetPath, 'utf8') : '';

    expect(source).toMatch(/\.poster\s*\{[^}]*display:\s*grid;/s);
    expect(source).toMatch(/\.sentence\s*\{[^}]*font:\s*400 clamp\(40px, 6\.9vw, 100px\)/s);
    expect(source).toMatch(/\.fw\s*\{[^}]*font:\s*500 max\(17px, 0\.27em\)/s);
    expect(source).toContain('.tk[data-set=\'true\']');
    expect(source).toContain('var(--lime)');
    expect(source).toContain('var(--rule)');
    expect(source).toContain('@media (max-width: 700px)');
    expect(source).toContain('@media (prefers-contrast: more)');
    expect(source).not.toContain('linear-gradient');
    expect(source).not.toContain('radial-gradient');
    expect(source).not.toContain('backdrop-filter');
  });

  it('gives the keycap a press state without all-transition', () => {
    const source = existsSync(stylesheetPath) ? readFileSync(stylesheetPath, 'utf8') : '';

    expect(source).toMatch(/\.key\s*\{[\s\S]*?padding:\s*0 0 6px;/);
    expect(source).toMatch(/\.key::before\s*\{[\s\S]*?background:\s*color-mix\(in srgb, var\(--client-accent\) 38%, #000\)/);
    expect(source).toMatch(/\.cap\s*\{[\s\S]*?transition:\s*transform 160ms var\(--out\), background-color 140ms ease;/);
    expect(source).toMatch(/\.key\[data-down='true'\] \.cap\s*\{[\s\S]*?transform:\s*translateY\(6px\)/s);
    expect(source).toContain('.key:focus-visible');
    expect(source).not.toMatch(/transition:\s*all\b/);
    expect(source).toContain('@media (hover: hover) and (pointer: fine)');
    expect(source).toContain('transform: none;');
  });

  it('keeps the reduced-motion contract and readable result states', () => {
    const source = existsSync(stylesheetPath) ? readFileSync(stylesheetPath, 'utf8') : '';

    expect(source).toMatch(/@media \(prefers-reduced-motion: reduce\)[\s\S]*?transition:\s*background-color 140ms ease;/);
    expect(source).toMatch(/\.status\s*\{[^}]*color:\s*var\(--success\);/s);
    expect(source).toMatch(/\.status\[data-tone='manual'\]\s*\{[^}]*color:\s*var\(--ink-2\);/s);
  });
});
