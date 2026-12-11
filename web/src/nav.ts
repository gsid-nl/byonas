import { computed, ref } from 'vue'

// Where the app is: a page and, on a page with tabs, a tab, kept in the
// URL hash (#storage/datasets) so back, reload and a link bring it back.

function parse() {
  const [page = '', tab = ''] = window.location.hash.replace(/^#\/?/, '').split('/')
  return { page, tab }
}

export const route = ref(parse())
window.addEventListener('hashchange', () => (route.value = parse()))

// go moves to a page, and a tab on it; each move is a step back can undo.
export function go(page: string, tab = '') {
  const hash = `#${page}${tab ? `/${tab}` : ''}`
  if (window.location.hash !== hash) window.location.hash = hash
  route.value = parse()
}

// useTab is the open tab of page, one of ids: the first when the URL
// names none or one that does not exist.
export function useTab<T extends string>(page: string, ids: readonly T[]) {
  return computed<T>(() => (route.value.page === page && ids.includes(route.value.tab as T) ? (route.value.tab as T) : ids[0]))
}
