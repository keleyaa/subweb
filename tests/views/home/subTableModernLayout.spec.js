import { existsSync, readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';

const componentPath = fileURLToPath(new URL('../../../src/views/home/SubTable.vue', import.meta.url));
const stylesheetPath = fileURLToPath(new URL('../../../src/views/home/subTableModern.css', import.meta.url));

describe('SubTable graphite studio card', () => {
  it('renders one focused studio card with inline input, target pills, output tray, and toolbox', () => {
    const source = readFileSync(componentPath, 'utf8');

    expect(source).toMatch(/<form[\s\S]*?class="studio-shell"/);
    expect(source).toContain('<section class="studio-card" aria-labelledby="conversion-title">');
    expect(source).toContain('id="conversion-title"');
    expect(source).toContain('class="input url-textarea"');
    expect(source).toContain('data-edit="target-extra"');
    expect(source).toContain('class="param-grid"');
    expect(source).toContain('class="editor"');
    expect(source).toContain('class="primary-btn primary-action-button"');
    expect(source).toContain('class="secondary-btn secondary-action-button result-action-button"');
    expect(source).toContain('class="output-tray"');
    expect(source).toContain('class="toolbox-card"');
    expect(source).toContain('subscriptionActionLabel');
  });

  it('keeps one embedded editor drawer instead of stacked forms or modals', () => {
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
    expect(source).toContain('在预览中显示完整 token');
    expect(source).toContain('displayLink');
    expect(source).toContain('displaySourceUrl');
    expect(source).toContain(':title="displayLink"');
    expect(source).toContain("copyResult(this.result.subUrl, 'subscription')");
    expect(source).not.toContain('copyResult(this.maskedSubUrl');
  });

  it('does not report generated links as copied before a copy operation succeeds', () => {
    const source = readFileSync(componentPath, 'utf8');

    expect(source).toContain('链接已生成，请手动复制');
    expect(source).not.toContain('转换链接已生成并复制');
  });

  it('opens and closes the editor drawer without modal semantics', () => {
    const source = readFileSync(componentPath, 'utf8');
    const stylesheet = existsSync(stylesheetPath) ? readFileSync(stylesheetPath, 'utf8') : '';

    expect(source).toContain('openEditor');
    expect(source).toContain('closeEditor');
    expect(source).not.toContain('role="dialog"');
    expect(source).not.toContain('aria-modal');
    expect(stylesheet).toContain('@starting-style');
    expect(stylesheet).toContain('@media (prefers-reduced-motion: reduce)');
  });

  it('toggles extra targets independently while keeping a selected extra target pill visible and preserving open editors', () => {
    const source = readFileSync(componentPath, 'utf8');
    const selectTargetMethod = source.slice(
      source.indexOf('selectTarget(value)'),
      source.indexOf('selectRemote(value)'),
    );

    expect(source).toContain(':aria-expanded="showExtraTargets"');
    expect(source).toContain('<div v-if="showExtraTargets" class="opts-extra">');
    expect(source).toContain('v-if="!showExtraTargets && isExtraTargetSelected"');
    expect(source).toMatch(/extraTargetsToggleLabel\(\)\s*\{\s*return this\.showExtraTargets\s*\?\s*'收起更多格式'\s*:\s*`更多格式 \(\$\{this\.extraTargets\.length\}\)`/);
    expect(selectTargetMethod).toContain('this.target = value;');
    expect(selectTargetMethod).not.toContain('closeEditor');
  });

  it('scopes inline error alerts near the invalid section', () => {
    const source = readFileSync(componentPath, 'utf8');
    const urlError = source.indexOf(`v-if="inlineError && invalidField === 'url'"`);
    const targetGroup = source.indexOf('aria-label="客户端格式"');
    const paramGrid = source.indexOf('class="param-grid"');
    const paramError = source.indexOf(`v-if="inlineError && invalidField !== 'url'"`);
    const editor = source.indexOf('id="editor"');

    expect(urlError).toBeGreaterThan(-1);
    expect(urlError).toBeLessThan(targetGroup);
    expect(paramError).toBeGreaterThan(paramGrid);
    expect(paramError).toBeLessThan(editor);
  });
});

describe('SubTable graphite studio surface constraints', () => {
  it('uses the graphite studio card structure without gradients or backdrop blur', () => {
    const source = existsSync(stylesheetPath) ? readFileSync(stylesheetPath, 'utf8') : '';

    expect(source).toMatch(/\.studio-shell\s*\{[^}]*display:\s*grid;/s);
    expect(source).toMatch(/\.studio-card\s*\{[^}]*background:\s*var\(--surface\);/s);
    expect(source).toMatch(/textarea\.input\.url-textarea\s*\{[^}]*min-height:\s*86px;[^}]*padding:\s*12px 14px;/s);
    expect(source).toMatch(/\.param-grid\s*\{[^}]*grid-template-columns:\s*repeat\(3,\s*minmax\(0,\s*1fr\)\);/s);
    expect(source).toMatch(/\.output-tray\s*\{[^}]*background:\s*var\(--surface-inset\);/s);
    expect(source).toMatch(/\.toolbox-card\s*\{[^}]*background:\s*var\(--surface\);/s);
    expect(source).toContain('var(--rule)');
    expect(source).toContain('@media (max-width: 700px)');
    expect(source).not.toContain('linear-gradient');
    expect(source).not.toContain('radial-gradient');
    expect(source).not.toContain('backdrop-filter');
  });

  it('gives the primary button a subtle press state without all-transition', () => {
    const source = existsSync(stylesheetPath) ? readFileSync(stylesheetPath, 'utf8') : '';

    expect(source).toMatch(
      /\.primary-action-button\s*\{[\s\S]*?transition:\s*transform 140ms var\(--out\), background-color 140ms ease;/,
    );
    expect(source).toMatch(/\.primary-action-button\[data-down='true'\]\s*\{[\s\S]*?transform:\s*translateY\(1px\)/s);
    expect(source).toContain('.primary-action-button:focus-visible');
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
