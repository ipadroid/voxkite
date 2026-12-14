import { nextTick } from 'vue'

let binding: { id: string; field: HTMLTextAreaElement; start: number; end: number; stop: AbortController } | undefined

function clear() {
  binding?.stop.abort()
  binding = undefined
}

// Only explicitly opted-in editors in this window can receive native dictation.
export function localDictation(action: string, id: string, text = ''): number | Promise<number> {
  const field = document.activeElement
  if (action === 'start') clear()
  if (!(field instanceof HTMLTextAreaElement) || !field.hasAttribute('data-dictation')
      || field.readOnly || field.disabled || field.closest('[inert]')) return 0
  const start = field.selectionStart
  const end = field.selectionEnd
  if (action === 'start') {
    const stop = new AbortController()
    binding = { id, field, start, end, stop }
    for (const event of ['input', 'blur', 'compositionstart']) {
      field.addEventListener(event, clear, { once: true, signal: stop.signal })
    }
    window.addEventListener('blur', clear, { once: true, signal: stop.signal })
    return 1
  }
  if (!binding || binding.id !== id || binding.field !== field ||
      binding.start !== start || binding.end !== end) return 0
  if (action === 'verify') return 1
  if (action !== 'insert' || !text) return 0
  clear()
  const expected = field.value.slice(0, start) + text + field.value.slice(end)
  field.setRangeText(text, start, end, 'end')
  field.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'insertText', data: text }))
  return nextTick(() => field.isConnected && field.value === expected ? 1 : -1)
}
