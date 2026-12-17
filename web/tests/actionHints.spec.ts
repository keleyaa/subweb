import { afterEach, expect, it, vi } from 'vitest';
import { installActionHints } from '../src/lib/actionHints';

class ElementFixture {
  dataset = { hint: '提示' };
  style: Record<string, string> = {};
  attributes = new Map<string, string>();
  isConnected = false;
  offsetWidth = 20;
  offsetHeight = 10;
  textContent = '';
  appendChild(child: ElementFixture): ElementFixture { return child; }
  setAttribute(name: string, value: string): void { this.attributes.set(name, value); }
  getAttribute(name: string): string | null { return this.attributes.get(name) ?? null; }
  removeAttribute(name: string): void { this.attributes.delete(name); }
  remove(): void { this.isConnected = false; }
  matches(selector: string): boolean { return selector === ':focus-visible'; }
  closest(): ElementFixture { return this; }
  contains(node: unknown): boolean { return node === this; }
  getClientRects(): number[] { return [1]; }
  getBoundingClientRect(): { left: number; top: number; bottom: number; width: number } {
    return { left: 0, top: 20, bottom: 30, width: 30 };
  }
}

class LabelFixture extends ElementFixture { control = null; }

afterEach(() => vi.unstubAllGlobals());

it('retains keyboard focus hints after typing', () => {
  const handlers = new Map<string, Array<(event: Record<string, unknown>) => void>>();
  const addEventListener = (type: string, callback: (event: Record<string, unknown>) => void): void => {
    const listeners = handlers.get(type) ?? [];
    listeners.push(callback);
    handlers.set(type, listeners);
  };
  const dispatch = (type: string, event: Record<string, unknown> = {}): void => {
    for (const listener of handlers.get(type) ?? []) listener(event);
  };
  const root = new ElementFixture();
  root.contains = () => true;
  const body = { append: (element: ElementFixture) => { element.isConnected = true; } };
  vi.stubGlobal('Element', ElementFixture);
  vi.stubGlobal('HTMLElement', ElementFixture);
  vi.stubGlobal('HTMLLabelElement', LabelFixture);
  vi.stubGlobal('Node', ElementFixture);
  vi.stubGlobal('MutationObserver', class { observe(): void {} disconnect(): void {} });
  vi.stubGlobal('document', {
    createElement: () => new ElementFixture(), addEventListener, body, documentElement: { clientWidth: 800 },
  });
  vi.stubGlobal('window', { matchMedia: () => ({ matches: false }), innerHeight: 600, addEventListener: () => {} });

  const dispose = installActionHints(root as unknown as HTMLElement);
  const first = new ElementFixture();
  const second = new ElementFixture();
  dispatch('keydown', { key: 'Tab' });
  dispatch('focusin', { target: first });
  expect(first.getAttribute('aria-describedby')).toBe('action-hint');
  dispatch('keydown', { key: 'x' });
  dispatch('focusout');
  dispatch('focusin', { target: second });
  expect(second.getAttribute('aria-describedby')).toBe('action-hint');
  dispatch('pointerdown');
  dispatch('focusin', { target: first });
  expect(first.getAttribute('aria-describedby')).toBeNull();
  dispose();
});
