// @vitest-environment happy-dom
import { createApp, nextTick } from 'vue';
import { afterEach, expect, it, onTestFinished, vi } from 'vitest';
import Turnstile from '../src/components/Turnstile.vue';

const scriptId = 'cf-turnstile-api';
function mountChallenge(api?: Partial<TurnstileApi>) {
  const callbacks: TurnstileRenderOptions[] = [];
  const tokens: string[] = [];
  const failed: boolean[] = [];
  if (api) window.turnstile = {
    render: (_, options) => String(callbacks.push(options)),
    ...api,
  };
  const host = document.body.appendChild(document.createElement('div'));
  const app = createApp(Turnstile, {
    siteKey: 'test', onToken: (token: string) => tokens.push(token),
    onLoadFailed: (value: boolean) => failed.push(value),
  });
  const challenge = app.mount(host) as unknown as { reset(): void };
  onTestFinished(() => { app.unmount(); host.remove(); });
  return { callbacks, failed, tokens, challenge, host };
}

afterEach(() => {
  delete window.turnstile;
  document.getElementById(scriptId)?.remove();
  vi.restoreAllMocks();
  vi.useRealTimers();
});

it('recovers after remove throws and ignores callbacks from the old widget', async () => {
  const remove = vi.fn(() => { throw new Error('already removed'); });
  const { host, callbacks, tokens, failed } = mountChallenge({ remove });
  callbacks[0]['error-callback']!();
  await nextTick();
  host.querySelector('button')!.click();
  await nextTick();
  expect(remove).toHaveBeenCalledTimes(1);
  expect(callbacks).toHaveLength(2);
  callbacks[1].callback!('new');
  callbacks[0].callback!('late');
  callbacks[0]['error-callback']!();
  expect(failed.at(-1)).toBe(false);
  expect(tokens.at(-1)).toBe('new');
});

it('restores the reset-only widget after an error, even for synchronous callbacks', () => {
  const reset = vi.fn(() => callbacks[0].callback!('recovered'));
  const { callbacks, failed, tokens, challenge } = mountChallenge({ reset });
  callbacks[0]['error-callback']!();
  callbacks[0].callback!('stale');
  expect(tokens).not.toContain('stale');
  challenge.reset();
  expect(reset).toHaveBeenCalledWith('1');
  expect(failed.at(-1)).toBe(false);
  expect(tokens.at(-1)).toBe('recovered');
  reset.mockImplementation(() => { throw new Error('failed reset'); });
  challenge.reset();
  callbacks[0].callback!('late');
  expect(tokens.at(-1)).toBe('');
  expect(failed.at(-1)).toBe(true);
});

it('replaces a settled script and retries a failed load without network requests', async () => {
  vi.spyOn(HTMLScriptElement.prototype, 'src', 'set').mockImplementation(() => {});
  const old = document.createElement('script');
  old.id = scriptId;
  document.head.appendChild(old);
  old.dispatchEvent(new Event('error'));
  const { host, failed } = mountChallenge();
  const fresh = document.getElementById(scriptId)!;
  expect(fresh).not.toBe(old);
  fresh.dispatchEvent(new Event('error'));
  await nextTick();
  expect(failed.at(-1)).toBe(true);
  host.querySelector('button')!.click();
  const retry = document.getElementById(scriptId)!;
  expect(retry).not.toBe(fresh);
  const render = vi.fn(() => 'new');
  window.turnstile = { render };
  retry.dispatchEvent(new Event('load'));
  expect(render).toHaveBeenCalledTimes(1);
  expect(failed.at(-1)).toBe(false);
});

it('bounds the wait for an orphaned pending script and ignores a late load', async () => {
  vi.useFakeTimers();
  const script = document.createElement('script');
  script.id = scriptId;
  script.dataset.turnstileLoading = 'true';
  document.head.appendChild(script);
  const { failed, host } = mountChallenge();
  expect(document.getElementById(scriptId)).toBe(script);
  await vi.advanceTimersByTimeAsync(15000);
  await nextTick();
  expect(failed.at(-1)).toBe(true);
  expect(host.querySelector('button')).not.toBeNull();
  const render = vi.fn(() => 'late');
  window.turnstile = { render };
  script.dispatchEvent(new Event('load'));
  expect(render).not.toHaveBeenCalled();
});

it('reports an undefined render result and reset can recover', async () => {
  const render = vi.fn((): string | undefined => undefined);
  const { host, failed, tokens, challenge } = mountChallenge({ render } as Partial<TurnstileApi>);
  await nextTick();
  expect(failed.at(-1)).toBe(true);
  expect(tokens.at(-1)).toBe('');
  expect(host.querySelector('button')).not.toBeNull();
  render.mockReturnValue('recovered');
  challenge.reset();
  expect(failed.at(-1)).toBe(false);
  expect(render.mock.calls).toHaveLength(2);
});

it('disables automatic retry and ignores a late success after failure', async () => {
  const remove = vi.fn();
  const { callbacks, tokens, host } = mountChallenge({ remove });
  expect(callbacks[0]).toHaveProperty('retry', 'never');
  callbacks[0]['error-callback']!();
  callbacks[0].callback!('stale');
  expect(tokens).not.toContain('stale');
  expect(remove).toHaveBeenCalledWith('1');
  await nextTick();
  host.querySelector('button')!.click();
  callbacks[1].callback!('fresh');
  expect(tokens.at(-1)).toBe('fresh');
});
