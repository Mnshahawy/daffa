/**
 * The stack of things floating over the page — dialogs, confirmations, open menus — so Escape
 * closes the TOP one, and only it.
 *
 * Each overlay used to listen for Escape on its own, in one of two ways, and both failed. On
 * its own element, Escape did nothing whenever focus was not inside it — after a click on a
 * menu item focus falls to <body>, so the dialog that item opened would not close. On the
 * document, one keypress reached every listener, so Escape in a menu inside a dialog closed
 * the menu AND the dialog under it. One listener and a stack is the fix for both: whatever was
 * opened last answers, wherever focus happens to be.
 */
interface Layer {
  close: () => void
}

const stack: Layer[] = []
let listening = false

function onKey(e: KeyboardEvent) {
  if (e.key !== 'Escape' || e.defaultPrevented || stack.length === 0) return
  // An IME composing text uses Escape to cancel the composition, not the dialog.
  if (e.isComposing) return
  e.preventDefault()
  stack[stack.length - 1].close()
}

/** Register an open overlay; call the returned function when it closes. */
export function openLayer(close: () => void): () => void {
  const layer: Layer = { close }
  stack.push(layer)
  if (!listening && typeof document !== 'undefined') {
    document.addEventListener('keydown', onKey)
    listening = true
  }
  return () => {
    const i = stack.indexOf(layer)
    if (i >= 0) stack.splice(i, 1)
  }
}

const FOCUSABLE =
  'a[href], button:not([disabled]), input:not([disabled]):not([type=hidden]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'

/** The keyboard-reachable elements inside `root`, in tab order of the document. */
export function focusables(root: HTMLElement): HTMLElement[] {
  return [...root.querySelectorAll<HTMLElement>(FOCUSABLE)].filter(
    (el) => !el.closest('[inert]') && el.getClientRects().length > 0,
  )
}

/**
 * Keep Tab inside `root`: from the last element it wraps to the first, and back. A modal that
 * lets Tab walk out of it leaves the keyboard user typing into a page they cannot see.
 */
export function trapTab(e: KeyboardEvent, root: HTMLElement) {
  if (e.key !== 'Tab') return
  const els = focusables(root)
  if (els.length === 0) {
    e.preventDefault()
    return
  }
  const first = els[0]
  const last = els[els.length - 1]
  const active = document.activeElement
  if (e.shiftKey && (active === first || !root.contains(active))) {
    e.preventDefault()
    last.focus()
  } else if (!e.shiftKey && (active === last || !root.contains(active))) {
    e.preventDefault()
    first.focus()
  }
}
