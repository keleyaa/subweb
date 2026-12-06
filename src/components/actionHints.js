// 提示只能来自作者编写的动作说明，不能从控件的值、可见文本或链接推断。
export function installActionHints(root) {
  const tip = document.createElement('div');
  tip.id = 'action-hint';
  tip.setAttribute('role', 'tooltip');
  const text = tip.appendChild(document.createElement('span'));
  const events = new AbortController();
  const hover = window.matchMedia('(any-hover: hover)');
  let owner, described, hovered, focused, timer;
  let keyboard = true;

  function close() {
    clearTimeout(timer);
    changes.disconnect();
    tip.remove();
    if (described) {
      const ids = (described.getAttribute('aria-describedby') || '').split(/\s+/).filter(id => id && id !== tip.id);
      if (ids.length) described.setAttribute('aria-describedby', ids.join(' '));
      else described.removeAttribute('aria-describedby');
    }
    described = owner = null;
  }

  function dismiss() {
    hovered = focused = null;
    close();
  }

  function place() {
    if (!owner?.getClientRects().length || described?.matches(':disabled')) return dismiss();
    if (text.textContent !== owner.dataset.hint) text.textContent = owner.dataset.hint;
    const box = owner.getBoundingClientRect();
    const x = box.left + (box.width - tip.offsetWidth) / 2;
    const above = box.top - tip.offsetHeight;
    tip.style.left = `${Math.max(8, Math.min(x, document.documentElement.clientWidth - tip.offsetWidth - 8))}px`;
    tip.style.top = `${above >= 4 ? above : Math.max(4, Math.min(box.bottom, window.innerHeight - tip.offsetHeight))}px`;
  }
  const changes = new MutationObserver(place);

  function update() {
    const next = hovered || focused;
    if (next === owner) return;
    close();
    if (!next) return;
    owner = next;
    const open = () => {
      described = next.control || next;
      if (!next.getClientRects().length || described.matches(':disabled')) return dismiss();
      document.body.append(tip);
      const ids = described.getAttribute('aria-describedby');
      described.setAttribute('aria-describedby', ids ? `${ids} ${tip.id}` : tip.id);
      place();
      changes.observe(root, { subtree: true, childList: true, attributes: true, attributeFilter: ['data-hint', 'disabled', 'style', 'open'] });
    };
    if (focused === next) open();
    else timer = setTimeout(open, 320);
  }

  const anchor = node => node instanceof Element && root.contains(node) ? node.closest('[data-hint]') : null;
  const on = (target, type, fn, capture = false) => target.addEventListener(type, fn, { capture, signal: events.signal });
  function trackPointer(e, node) {
    if (e.pointerType !== 'mouse' || !hover.matches || (node instanceof Node && tip.contains(node))) return;
    if (anchor(e.target) === anchor(e.relatedTarget) && !tip.contains(e.target)) return;
    hovered = anchor(node);
    update();
  }
  on(document, 'pointerover', e => trackPointer(e, e.target));
  on(document, 'pointerout', e => trackPointer(e, e.relatedTarget));
  on(document, 'focusin', e => {
    focused = keyboard && e.target.matches(':focus-visible') ? anchor(e.target) : null;
    hovered = null;
    update();
  });
  on(document, 'focusout', () => { focused = null; update(); });
  on(document, 'pointerdown', () => { keyboard = false; dismiss(); }, true);
  on(document, 'keydown', e => {
    keyboard = e.key === 'Tab' || e.key.startsWith('Arrow');
    if (keyboard) return;
    if (e.key === 'Escape' && tip.isConnected) {
      e.preventDefault();
      e.stopPropagation();
    }
    dismiss();
  }, true);
  on(document, 'click', dismiss, true);
  on(document, 'scroll', dismiss, true);
  on(window, 'resize', dismiss);
  on(window, 'blur', dismiss);
  return () => { events.abort(); dismiss(); };
}
