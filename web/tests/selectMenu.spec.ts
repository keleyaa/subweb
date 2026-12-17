// @vitest-environment happy-dom
import { createApp, nextTick } from 'vue';
import { expect, it, onTestFinished, vi } from 'vitest';
import SelectMenu from '../src/components/SelectMenu.vue';

function mountMenu(count: number, selected = 0) {
  const options = Array.from({ length: count }, (_, index) => ({
    value: String(index),
    label: `Rule ${index + 1}`,
  }));
  const host = document.body.appendChild(document.createElement('div'));
  const app = createApp(SelectMenu, { options, modelValue: String(selected), ariaLabel: 'Rules' });
  app.mount(host);
  onTestFinished(() => {
    app.unmount();
    host.remove();
  });
  return host.querySelector<HTMLButtonElement>('[role="combobox"]')!;
}

async function press(key: string) {
  document.activeElement!.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
  await nextTick();
}

it('links the trigger to the open list and exposes the highlighted option while navigating', async () => {
  const trigger = mountMenu(3);
  expect(trigger.hasAttribute('aria-controls')).toBe(false);
  trigger.focus();
  await press('Enter');
  const list = document.querySelector('[role="listbox"]')!;
  const options = list.querySelectorAll('[role="option"]');
  expect(document.activeElement).toBe(list);
  expect(trigger.getAttribute('aria-controls')).toBe(list.id);
  expect(document.getElementById(list.id)).toBe(list);

  function expectActive(index: number) {
    const id = list.getAttribute('aria-activedescendant');
    expect(id).toBe(options[index].id);
    expect(document.getElementById(id!)).toBe(options[index]);
    expect(options[index].classList.contains('active')).toBe(true);
  }

  expectActive(0);
  await press('ArrowDown');
  expectActive(1);
  await press('End');
  expectActive(2);
  await press('Home');
  expectActive(0);
  await press('ArrowUp');
  expectActive(2);
  expect(options[0].getAttribute('aria-selected')).toBe('true');
  await press('Escape');
  expect(document.activeElement).toBe(trigger);
  expect(trigger.hasAttribute('aria-controls')).toBe(false);
});

it('omits the active descendant when the list has no options', async () => {
  mountMenu(0).click();
  await nextTick();
  const list = document.querySelector('[role="listbox"]')!;
  expect(list.hasAttribute('aria-activedescendant')).toBe(false);
});

it('scrolls to the selected option on open and follows keyboard navigation in a long list', async () => {
  const scroll = vi.spyOn(Element.prototype, 'scrollIntoView');
  onTestFinished(() => scroll.mockRestore());
  const trigger = mountMenu(10, 8);
  trigger.click();
  await nextTick();
  const options = document.querySelectorAll('[role="option"]');

  function expectScrollTo(index: number) {
    expect(scroll).toHaveBeenLastCalledWith({ block: 'nearest' });
    expect(scroll.mock.contexts.at(-1)).toBe(options[index]);
    scroll.mockClear();
  }

  expectScrollTo(8);
  await press('End');
  expectScrollTo(9);
  await press('End');
  expectScrollTo(9);
  await press('ArrowDown');
  expectScrollTo(0);
  await press('ArrowUp');
  expectScrollTo(9);
  await press('Home');
  expectScrollTo(0);
});

it('keeps the keyboard highlight when scrolling moves another option under the pointer', async () => {
  mountMenu(10).click();
  await nextTick();
  const list = document.querySelector('[role="listbox"]')!;
  const options = list.querySelectorAll('[role="option"]');
  options[2].dispatchEvent(new MouseEvent('mousemove', { bubbles: true }));
  await nextTick();
  expect(list.getAttribute('aria-activedescendant')).toBe(options[2].id);

  await press('End');
  options[6].dispatchEvent(new MouseEvent('mouseenter'));
  await nextTick();
  expect(list.getAttribute('aria-activedescendant')).toBe(options[9].id);
});
