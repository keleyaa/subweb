// @vitest-environment happy-dom
import { createApp, nextTick } from 'vue';
import { expect, it, onTestFinished } from 'vitest';
import App from '../src/App.vue';

it('disables rule providers and explains the selected target, list or custom rules', async () => {
  const host = document.body.appendChild(document.createElement('div'));
  const app = createApp(App);
  app.mount(host);
  onTestFinished(() => {
    app.unmount();
    host.remove();
  });
  const row = (name: string) => Array.from(host.querySelectorAll('label')).find(el => el.textContent?.includes(name))!;
  const rules = row('精简').querySelector('input')!;
  expect(rules.disabled).toBe(false);
  expect(row('精简').textContent).toContain('YAML');
  rules.click();
  await nextTick();
  const select = async (label: string) => {
    Array.from(host.querySelectorAll<HTMLButtonElement>('[role="radio"]')).find(el => el.textContent?.includes(label))!.click();
    await nextTick();
  };
  await select('Loon');
  expect(rules.disabled).toBe(true);
  expect(rules.checked).toBe(false);
  expect(row('精简').textContent).toContain('目标');
  await select('Stash');
  expect(rules.disabled).toBe(false);
  const list = row('仅输出节点列表').querySelector('input')!;
  list.click();
  await nextTick();
  expect(rules.disabled).toBe(true);
  expect(row('精简').textContent).toContain('节点列表');
  list.click();
  const certGroup = Array.from(host.querySelectorAll('[role="radiogroup"]')).find(el => el.textContent?.includes('严格校验'))!;
  const certLabel = certGroup.closest('.field')!.querySelector('.field-label')!.textContent!.trim();
  expect.soft(certGroup.getAttribute('aria-label')).toBe(certLabel);
  const remote = host.querySelector<HTMLButtonElement>('#opt-remote')!;
  const remoteLabel = host.querySelector('label[for="opt-remote"]')!.textContent!.trim();
  expect.soft(remote.getAttribute('aria-label')).toBe(remoteLabel);
  remote.click();
  await nextTick();
  expect.soft(host.querySelector('[role="listbox"]')?.getAttribute('aria-label')).toBe(remoteLabel);
  Array.from(document.querySelectorAll<HTMLElement>('[role="option"]')).find(el => el.textContent?.includes('自定义'))!.click();
  await nextTick();
  const custom = host.querySelector<HTMLInputElement>('#opt-remote-custom')!;
  expect(custom.labels?.[0]?.textContent).toBe('自定义远程 .ini 地址');
  expect(custom.hasAttribute('aria-label')).toBe(false);
  expect(rules.disabled).toBe(true);
  expect(row('精简').textContent).toContain('内置规则');
});

it('counts whitespace-only filters as default settings', async () => {
  const host = document.body.appendChild(document.createElement('div'));
  const app = createApp(App);
  app.mount(host);
  onTestFinished(() => {
    app.unmount();
    host.remove();
  });
  const badge = () => host.querySelector('.disclosure-right .badge')?.textContent;
  expect(badge()).toBe('默认配置');
  for (const id of ['#opt-include', '#opt-exclude']) {
    const field = host.querySelector<HTMLInputElement>(id)!;
    field.value = '  　';
    field.dispatchEvent(new Event('input'));
  }
  await nextTick();
  expect(badge()).toBe('默认配置');
});
