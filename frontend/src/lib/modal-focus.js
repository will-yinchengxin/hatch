const dialogSelector = '[role="dialog"], [role="alertdialog"]';
const focusableSelector = 'button, input, select, textarea, a[href], summary, [contenteditable="true"], [tabindex]';

export function manageModalFocus(document) {
  const view = document.defaultView;
  const root = document.documentElement;
  let top;
  let returnFocus;
  let openers = new Map();

  function visible(element) {
    return element?.getClientRects().length > 0 &&
      (!view || view.getComputedStyle(element).visibility === 'visible');
  }

  function canFocus(element) {
    return element?.isConnected && visible(element) &&
      !element.matches(':disabled, [aria-disabled="true"]') && !element.closest('[inert]');
  }

  function visibleModals() {
    return Array.from(document.querySelectorAll('[data-escape-modal]')).filter(visible);
  }

  function topModal(modals = visibleModals()) {
    // Confirmations paint above the other backdrops, which share a z-index.
    return modals.find(modal => modal.dataset.escapeModal === 'cancelConfirm') ?? modals[modals.length - 1];
  }

  function tabStops(panel) {
    return Array.from(panel.querySelectorAll(focusableSelector)).filter(element =>
      canFocus(element) && (element.tabIndex >= 0 ||
        element.matches('summary:not([tabindex]), [contenteditable="true"]:not([tabindex])')));
  }

  function focusInside(panel) {
    if (!panel) return;
    const initial = Array.from(panel.querySelectorAll('[data-modal-focus], [autofocus]')).find(canFocus);
    (initial ?? tabStops(panel)[0] ?? panel).focus({ preventScroll: true });
  }

  function sync() {
    const modals = visibleModals();
    const next = topModal(modals);
    const active = document.activeElement;
    const opener = openers.get(top);
    const previous = top;
    if (next && !previous) returnFocus = active;
    openers = new Map(modals.map(modal => [modal, openers.has(modal) ? openers.get(modal) : active]));
    top = next;

    if (next !== previous) root.classList.toggle('modal-scroll-locked', !!next);
    if (!next) {
      if (previous && canFocus(returnFocus)) returnFocus.focus({ preventScroll: true });
      returnFocus = undefined;
      return;
    }

    const panel = next.querySelector(dialogSelector);
    if (!panel || panel.contains(active)) return;
    if (next !== previous && canFocus(opener) && panel.contains(opener)) {
      opener.focus({ preventScroll: true });
    } else {
      focusInside(panel);
    }
  }

  function keepFocusInside(event) {
    const panel = topModal()?.querySelector(dialogSelector);
    if (panel && !panel.contains(event.target)) focusInside(panel);
  }

  const observer = view && new view.MutationObserver(sync);
  if (observer) {
    observer.observe(document.body, {
      childList: true,
      subtree: true,
      attributes: true,
      attributeFilter: ['style', 'hidden', 'class', 'disabled', 'open', 'inert'],
    });
    sync();
  }
  document.addEventListener('focusin', keepFocusInside);

  return {
    topModal,
    trapTab(event) {
      const panel = topModal()?.querySelector(dialogSelector);
      if (!panel) return;
      const stops = tabStops(panel);
      const index = stops.indexOf(document.activeElement);
      const next = event.shiftKey
        ? (index <= 0 ? stops.length - 1 : index - 1)
        : (index + 1) % stops.length;
      event.preventDefault();
      event.stopImmediatePropagation();
      (stops[next] ?? panel).focus();
    },
    destroy() {
      observer?.disconnect();
      document.removeEventListener('focusin', keepFocusInside);
      if (top) root.classList.remove('modal-scroll-locked');
      openers.clear();
      top = returnFocus = undefined;
    },
  };
}
