import { onBeforeUnmount, onMounted, ref, useTemplateRef } from 'vue'

// A menu or panel that drops down from a button: a click outside it or
// Escape closes it, and Escape gives the focus back to its button.
export function usePopup() {
  const open = ref(false)
  const root = useTemplateRef<HTMLElement>('root')
  const button = useTemplateRef<HTMLButtonElement>('button')

  function outside(e: PointerEvent) {
    if (open.value && root.value && !root.value.contains(e.target as Node)) open.value = false
  }
  function escape(e: KeyboardEvent) {
    if (open.value && e.key === 'Escape') {
      open.value = false
      button.value?.focus()
    }
  }
  onMounted(() => {
    document.addEventListener('pointerdown', outside)
    document.addEventListener('keydown', escape)
  })
  onBeforeUnmount(() => {
    document.removeEventListener('pointerdown', outside)
    document.removeEventListener('keydown', escape)
  })
  return { open, toggle: () => (open.value = !open.value) }
}
