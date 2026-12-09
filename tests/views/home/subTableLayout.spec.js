import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import { getSubLink } from '../../../src/views/home/index.js';

const sourcePath = fileURLToPath(new URL('../../../src/views/home/SubTable.vue', import.meta.url));

describe('SubTable studio card layout', () => {
  it('orders the studio card sections before the output tray and toolbox', () => {
    const source = readFileSync(sourcePath, 'utf8');
    const urlInput = source.indexOf('id="subscription-urls"');
    const targetGroup = source.indexOf('aria-label="客户端格式"');
    const configToken = source.indexOf('data-edit="config"');
    const moreToken = source.indexOf('data-edit="more"');
    const apiToken = source.indexOf('data-edit="api"');
    const editor = source.indexOf('id="editor"');
    const primaryAction = source.indexOf('primary-action-button');
    const outputTray = source.indexOf('class="output-tray"');
    const toolboxCard = source.indexOf('class="toolbox-card"');

    expect(urlInput).toBeGreaterThan(-1);
    expect(targetGroup).toBeGreaterThan(urlInput);
    expect(configToken).toBeGreaterThan(targetGroup);
    expect(moreToken).toBeGreaterThan(configToken);
    expect(apiToken).toBeGreaterThan(moreToken);
    expect(editor).toBeGreaterThan(apiToken);
    expect(primaryAction).toBeGreaterThan(editor);
    expect(outputTray).toBeGreaterThan(primaryAction);
    expect(toolboxCard).toBeGreaterThan(outputTray);
  });

  it('contains no local template UI, state, imports, or browser storage access', () => {
    const source = readFileSync(sourcePath, 'utf8');
    const forbiddenMarkers = [
      ['template', 'controls'].join('-'),
      ['template', 'name'].join('-'),
      ['saved', 'template'].join('-'),
      `${'保存'}${'模板'}`,
      `${'应用'}${'模板'}`,
      `${'本机'}${'模板'}`,
      `${'清空'}${'模板'}`,
      ['loadLocal', 'Templates'].join(''),
      ['saveLocal', 'Templates'].join(''),
      ['selected', 'TemplateId'].join(''),
      ['template', 'Name'].join(''),
      ['templates', ': []'].join(''),
      ['this', 'templates'].join('.'),
      ['create', 'TemplateId'].join(''),
      ['save', 'Template'].join(''),
      ['apply', 'Template'].join(''),
      ['delete', 'Template'].join(''),
      ['clear', 'Templates'].join(''),
      ['features', 'templates'].join('/'),
      ['local', 'Storage'].join(''),
      ['session', 'Storage'].join(''),
    ];

    for (const marker of forbiddenMarkers) {
      expect(source).not.toContain(marker);
    }
  });

  it('opens one editor at a time and restores focus to the triggering token', () => {
    const source = readFileSync(sourcePath, 'utf8');

    expect(source).toMatch(/activeEditor:\s*null/);
    expect(source).toContain('lastTrigger');
    expect(source).toContain('openEditor(kind, event)');
    expect(source).toContain('closeEditor()');
    expect(source).toContain('this.lastTrigger?.focus?.({ preventScroll: true })');
    expect(source).toContain("if (event.key === 'Escape' && this.activeEditor)");
  });

  it('keeps advanced parameter edits as a draft until an explicit save or reset action', () => {
    const source = readFileSync(sourcePath, 'utf8');

    expect(source).toContain('moreConfigDraft');
    expect(source).toContain('applyMoreConfig');
    expect(source).toContain('resetMoreConfig');
    expect(source).toContain('保存高级参数');
    expect(source).toContain('重置高级参数');
  });

  it('names the blank remote-config choice as the backend default', () => {
    const source = readFileSync(sourcePath, 'utf8');

    expect(source).toContain('后端默认配置');
    expect(source).toContain('请先输入远程配置地址，或选择后端默认配置');
  });

  it('omits the config parameter for the backend default and encodes selected presets', () => {
    const api = 'https://api.ml1.one';
    const urls = 'https://subscription.example.test/a\nhttps://subscription.example.test/b';
    const target = 'clash';
    const moreConfig = {};
    const remotePreset =
      'https://raw.githubusercontent.com/ACL4SSR/ACL4SSR/master/Clash/config/ACL4SSR_Online.ini';

    const backendDefaultLink = getSubLink(urls, api, target, '', false, moreConfig);
    const remotePresetLink = getSubLink(urls, api, target, remotePreset, false, moreConfig);

    expect(backendDefaultLink).toBe(
      'https://api.ml1.one/sub?target=clash&url=https%3A%2F%2Fsubscription.example.test%2Fa%7Chttps%3A%2F%2Fsubscription.example.test%2Fb',
    );
    expect(backendDefaultLink).not.toContain('config=');
    expect(remotePresetLink).toBe(backendDefaultLink + '&config=' + encodeURIComponent(remotePreset));
  });
});
