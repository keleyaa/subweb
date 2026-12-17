// Accessible action-hint tooltip controller.
// Hints read strictly from static `data-hint` attributes so credentials never enter tooltips.

export function installActionHints(root: HTMLElement): () => void {
  const tip = document.createElement('div');
  tip.id = 'action-hint';
  tip.setAttribute('role', 'tooltip');
  const text = tip.appendChild(document.createElement('span'));
  const events = new AbortController();
  const hoverMedia = window.matchMedia('(any-hover: hover)');

  let owner: HTMLElement | null = null;
  let described: HTMLElement | null = null;
  let hovered: HTMLElement | null = null;
  let focused: HTMLElement | null = null;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let keyboard = true;

  function close(): void {
    if (timer !== undefined) clearTimeout(timer);
    changes.disconnect();
    tip.remove();
    tip.style.left = '';
    tip.style.top = '';
    if (described) {
      const ids = (described.getAttribute('aria-describedby') ?? '')
        .split(/\s+/u)
        .filter((id) => id && id !== tip.id);
      if (ids.length > 0) described.setAttribute('aria-describedby', ids.join(' '));
      else described.removeAttribute('aria-describedby');
    }
    described = null;
    owner = null;
  }

  function dismiss(): void {
    hovered = null;
    focused = null;
    close();
  }

  function place(): void {
    if (!owner || owner.getClientRects().length === 0 || described?.matches(':disabled')) {
      dismiss();
      return;
    }
    const hint = owner.dataset.hint ?? '';
    if (!hint) {
      dismiss();
      return;
    }
    if (text.textContent !== hint) text.textContent = hint;
    const box = owner.getBoundingClientRect();
    const x = box.left + (box.width - tip.offsetWidth) / 2;
    const above = box.top - tip.offsetHeight;
    const maxLeft = document.documentElement.clientWidth - tip.offsetWidth - 8;
    tip.style.left = `${Math.max(8, Math.min(x, maxLeft))}px`;
    tip.style.top = `${above >= 4 ? above : Math.max(4, Math.min(box.bottom, window.innerHeight - tip.offsetHeight))}px`;
  }

  const changes = new MutationObserver(place);

  function resolveControl(element: HTMLElement): HTMLElement {
    if (element instanceof HTMLLabelElement && element.control instanceof HTMLElement) {
      return element.control;
    }
    return element;
  }

  function update(): void {
    const next = hovered ?? focused;
    if (next === owner) return;
    close();
    if (!next) return;
    owner = next;
    const open = (): void => {
      described = resolveControl(next);
      if (next.getClientRects().length === 0 || described.matches(':disabled')) {
        dismiss();
        return;
      }
      document.body.append(tip);
      const existing = described.getAttribute('aria-describedby');
      described.setAttribute('aria-describedby', existing ? `${existing} ${tip.id}` : tip.id);
      place();
      changes.observe(root, {
        subtree: true,
        childList: true,
        attributes: true,
        attributeFilter: ['data-hint', 'disabled', 'style', 'open'],
      });
    };
    if (focused === next) open();
    else timer = setTimeout(open, 320);
  }

  function anchor(node: EventTarget | null): HTMLElement | null {
    if (!(node instanceof Element) || !root.contains(node)) return null;
    const match = node.closest('[data-hint]');
    return match instanceof HTMLElement ? match : null;
  }

  function trackPointer(event: PointerEvent, node: EventTarget | null): void {
    if (event.pointerType !== 'mouse' || !hoverMedia.matches || (node instanceof Node && tip.contains(node))) {
      return;
    }
    if (anchor(event.target) === anchor(event.relatedTarget) && !(event.target instanceof Node && tip.contains(event.target))) {
      return;
    }
    hovered = anchor(node);
    update();
  }

  document.addEventListener('pointerover', (e) => trackPointer(e, e.target), { signal: events.signal });
  document.addEventListener('pointerout', (e) => trackPointer(e, e.relatedTarget), { signal: events.signal });
  document.addEventListener(
    'focusin',
    (e) => {
      const target = e.target instanceof Element ? e.target : null;
      focused = keyboard && target?.matches(':focus-visible') ? anchor(target) : null;
      hovered = null;
      update();
    },
    { signal: events.signal },
  );
  document.addEventListener('focusout', () => { focused = null; update(); }, { signal: events.signal });
  document.addEventListener('pointerdown', () => { keyboard = false; dismiss(); }, { capture: true, signal: events.signal });
  document.addEventListener(
    'keydown',
    (e) => {
      if (e.key === 'Tab' || e.key.startsWith('Arrow')) {
        keyboard = true;
        return;
      }
      if (e.key === 'Escape' && tip.isConnected) {
        e.preventDefault();
        e.stopPropagation();
      }
      dismiss();
    },
    { capture: true, signal: events.signal },
  );
  document.addEventListener('click', dismiss, { capture: true, signal: events.signal });
  document.addEventListener('scroll', dismiss, { capture: true, signal: events.signal });
  window.addEventListener('resize', dismiss, { signal: events.signal });
  window.addEventListener('blur', dismiss, { signal: events.signal });

  return () => {
    events.abort();
    dismiss();
  };
}
