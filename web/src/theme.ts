import { ref, watch } from 'vue'

// Light or dark: the system's choice unless the user picks one, remembered in
// this browser. tailwind.css reads data-theme on <html>.

export type Theme = 'auto' | 'light' | 'dark'

const KEY = 'byonas-theme'

function stored(): Theme {
  try {
    const v = localStorage.getItem(KEY)
    return v === 'light' || v === 'dark' ? v : 'auto'
  } catch {
    return 'auto'
  }
}

export const theme = ref<Theme>(stored())

watch(
  theme,
  (t) => {
    const root = document.documentElement
    if (t === 'auto') delete root.dataset.theme
    else root.dataset.theme = t
    try {
      if (t === 'auto') localStorage.removeItem(KEY)
      else localStorage.setItem(KEY, t)
    } catch {
      // Private mode: the choice lasts until the page is closed.
    }
  },
  { immediate: true },
)
