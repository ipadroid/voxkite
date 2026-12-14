import { nextTick, onUnmounted, watch, type Ref } from 'vue'

export interface UseDialogFocusOptions {
  /** 按 Esc 时的关闭回调（由调用方关闭弹窗状态）。 */
  onEscape?: () => void
  /**
   * 打开后的初始聚焦选择器（相对弹窗容器）。不传时聚焦第一个可聚焦元素。
   * 危险确认应传取消按钮选择器，使默认焦点落在“取消”上。
   */
  initialFocusSelector?: string | (() => string | undefined)
}

const FOCUSABLE_SELECTOR =
  'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'

/**
 * 共享弹窗焦点管理：打开时进入焦点、Tab 在弹窗内循环、Esc 关闭、关闭后返回触发点。
 *
 * 使用方式（下一批页面接入参照）：
 * ```ts
 * const dialogRef = ref<HTMLElement | null>(null)
 * useDialogFocus(dialogRef, computed(() => store.dialogOpen), {
 *   onEscape: () => store.closeDialog(),
 *   initialFocusSelector: () => confirmDanger.value ? '[data-testid="cancel-btn"]' : undefined
 * })
 * ```
 * 模板里把容器元素绑到 dialogRef，并保证弹窗在 `open` 为真时才渲染容器根节点。
 * 危险操作确认时把 initialFocusSelector 指向取消按钮即可实现“默认聚焦取消”；
 * 确认状态变化后可调用返回的 focusInitial() 重新聚焦。
 */
export function useDialogFocus(
  containerRef: Ref<HTMLElement | null>,
  isOpen: Ref<boolean> | (() => boolean),
  options: UseDialogFocusOptions = {}
) {
  let active = false
  let triggerElement: HTMLElement | null = null

  function openNow(): boolean {
    return typeof isOpen === 'function' ? (isOpen as () => boolean)() : isOpen.value
  }

  function focusableElements(): HTMLElement[] {
    const root = containerRef.value
    if (!root) return []
    return Array.from(root.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter(
      (el) => !el.hasAttribute('disabled')
    )
  }

  function focusInitial() {
    const root = containerRef.value
    if (!root || !openNow()) return
    const selector =
      typeof options.initialFocusSelector === 'function'
        ? options.initialFocusSelector()
        : options.initialFocusSelector
    const preferred = selector ? root.querySelector<HTMLElement>(selector) : null
    const target = preferred ?? focusableElements()[0]
    target?.focus()
  }

  function handleKeydown(ev: KeyboardEvent) {
    if (!active || !openNow()) return
    if (ev.key === 'Escape') {
      ev.preventDefault()
      options.onEscape?.()
      return
    }
    if (ev.key !== 'Tab') return
    const items = focusableElements()
    if (items.length === 0) {
      ev.preventDefault()
      return
    }
    const first = items[0]
    const last = items[items.length - 1]
    const current = document.activeElement as HTMLElement | null
    if (!current || !items.includes(current)) {
      ev.preventDefault()
      first.focus()
    } else if (ev.shiftKey && current === first) {
      ev.preventDefault()
      last.focus()
    } else if (!ev.shiftKey && current === last) {
      ev.preventDefault()
      first.focus()
    }
  }

  function activate() {
    if (active) return
    active = true
    triggerElement =
      typeof document !== 'undefined' && document.activeElement instanceof HTMLElement
        ? document.activeElement
        : null
    if (typeof window !== 'undefined') {
      window.addEventListener('keydown', handleKeydown, true)
    }
    void nextTick(focusInitial)
  }

  function deactivate(restoreFocus = true) {
    if (!active) return
    active = false
    if (typeof window !== 'undefined') {
      window.removeEventListener('keydown', handleKeydown, true)
    }
    if (restoreFocus && triggerElement && triggerElement.isConnected) {
      triggerElement.focus()
    }
    triggerElement = null
  }

  watch(
    () => openNow(),
    (open) => {
      if (open) {
        activate()
      } else {
        deactivate()
      }
    },
    { immediate: true, flush: 'post' }
  )

  onUnmounted(() => deactivate(false))

  return { activate, deactivate, focusInitial, handleKeydown }
}
