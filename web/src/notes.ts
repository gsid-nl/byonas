import { computed, ref } from 'vue'
import { getOverview, type Overview } from './api'

// The notes of the overview, shared by its Good to know card and the notes
// button in the top bar. Notes can be hidden in this browser. A note is
// known by its text with the numbers left out, so "45% done" stays hidden at
// 46%; once a note is gone from the overview its hiding is forgotten, so it
// shows again when it comes back.

const HIDDEN = 'byonas-dismissed-notes'

export const notes = ref<string[]>([])
export const attention = ref<string[]>([])
const hidden = ref<string[]>(JSON.parse(localStorage.getItem(HIDDEN) ?? '[]'))
let updated = 0

const key = (n: string) => n.replace(/\d+(?:[.,]\d+)?/g, '#')
export const isHidden = (n: string) => hidden.value.includes(key(n))
export const shownNotes = computed(() => notes.value.filter((n) => !isHidden(n)))
export const hiddenCount = computed(() => notes.value.length - shownNotes.value.length)

function keep(list: string[]) {
  hidden.value = list
  localStorage.setItem(HIDDEN, JSON.stringify(list))
}
export const hide = (n: string) => keep([...hidden.value, key(n)])
export const show = (n: string) => keep(hidden.value.filter((k) => k !== key(n)))
export const hideAll = () => keep(notes.value.map(key))
export const showAll = () => keep([])

// fromOverview takes the notes of an overview just read.
export function fromOverview(o: Overview) {
  notes.value = o.notes
  attention.value = o.attention
  updated = Date.now()
  const keys = o.notes.map(key)
  keep(hidden.value.filter((k) => keys.includes(k)))
}

// refresh reads the overview again, unless it was read in the last maxAge
// ms (the overview page reads it too). Errors are the caller's.
export async function refresh(maxAge = 25_000) {
  if (Date.now() - updated < maxAge) return
  fromOverview(await getOverview())
}
