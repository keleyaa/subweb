// @vitest-environment happy-dom
import { createApp, nextTick } from 'vue';
import { afterEach, expect, it, onTestFinished, vi } from 'vitest';
import App from '../src/App.vue';

afterEach(() => vi.unstubAllGlobals());

async function studio() {
  vi.stubGlobal('__SUBWEB_CONFIG__', { apiUrl: 'https://api.example.com' });
  const host = document.body.appendChild(document.createElement('div'));
  const app = createApp(App);
  app.mount(host);
  onTestFinished(() => {
    app.unmount();
    host.remove();
  });
  const source = host.querySelector<HTMLTextAreaElement>('#src')!;
  source.value = 'https://source.example/sub';
  source.dispatchEvent(new Event('input'));
  await nextTick();
  return host;
}

it.each(['include', 'exclude', 'target', 'provider'])('opens advanced options and describes the %s error', async field => {
  const host = await studio();
  const control = (label: string) => [...host.querySelectorAll('label')].find(el => el.textContent?.includes(label))!.querySelector('input')!;
  const provider = control('客户端直连拉取');
  const button = host.querySelector<HTMLButtonElement>('.disclosure-trigger')!;
  expect(button.getAttribute('aria-expanded')).toBe('false');
  if (field === 'include' || field === 'exclude') {
    const input = host.querySelector<HTMLInputElement>('#opt-' + field)!;
    input.value = 'X'.repeat(4097);
    input.dispatchEvent(new Event('input'));
  } else {
    provider.click();
    if (field === 'target') {
      const other = [...host.querySelectorAll<HTMLButtonElement>('.client-tile')].find(el => el.textContent?.includes('Quantumult X'))!;
      other.click();
    } else {
      control('仅输出节点列表').click();
    }
  }
  await nextTick();
  host.querySelector<HTMLButtonElement>('.btn.primary')!.click();
  await nextTick();
  expect(host.querySelector('#conversion-error')).not.toBeNull();
  expect(button.getAttribute('aria-expanded')).toBe('true');
  expect(host.querySelector('#src')!.hasAttribute('aria-invalid')).toBe(false);
  const invalid = field === 'target' ? host.querySelector('[role="radiogroup"]')! : field === 'provider' ? provider : host.querySelector('#opt-' + field)!;
  expect(invalid.getAttribute('aria-invalid')).toBe('true');
  expect(invalid.getAttribute('aria-describedby')?.split(' ')).toContain('conversion-error');
});
