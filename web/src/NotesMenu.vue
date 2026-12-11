<script setup lang="ts">
import { computed } from 'vue'
import Icon from './Icon.vue'
import { Unauthorized } from './api'
import { useLive } from './live'
import { attention, hiddenCount, hide, hideAll, isHidden, notes, refresh, show, showAll, shownNotes } from './notes'
import { usePopup } from './popup'

// The notes button in the top bar: what needs attention and what is good
// to know, hidden notes included, so a note hidden on the overview can be
// brought back. It keeps up with the overview on every page.

const emit = defineEmits<{ overview: []; unauthorized: [] }>()
const { open, toggle } = usePopup()

const count = computed(() => attention.value.length + shownNotes.value.length)
const label = computed(() => {
  if (attention.value.length) return `${attention.value.length} need${attention.value.length === 1 ? 's' : ''} attention`
  if (count.value) return `${count.value} note${count.value === 1 ? '' : 's'}`
  return 'Notes'
})

useLive(async () => {
  try {
    await refresh()
  } catch (e) {
    if (e instanceof Unauthorized) emit('unauthorized')
    // Otherwise the pages show what is wrong.
  }
}, 15_000)

function toOverview() {
  open.value = false
  emit('overview')
}
</script>

<template>
  <div ref="root" class="dropdown">
    <button
      ref="button"
      type="button"
      :class="['icon-button', 'notes-button', { 'notes-button--warn': attention.length }]"
      :title="label"
      :aria-label="label"
      :aria-expanded="open"
      aria-haspopup="true"
      @click="toggle"
    >
      <Icon name="notice" />
      <span v-if="count" class="notes-button__count" aria-hidden="true">{{ count }}</span>
    </button>
    <div v-if="open" class="dropdown__panel notes-panel" role="region" aria-label="Notes">
      <template v-if="attention.length">
        <h2 class="notes-panel__title warn-text"><Icon name="alert" /> Needs attention</h2>
        <ul class="notes-panel__list">
          <li v-for="a in attention" :key="a">{{ a }}</li>
        </ul>
      </template>
      <div class="notes-panel__head">
        <h2 class="notes-panel__title">Good to know</h2>
        <button v-if="hiddenCount" type="button" class="linklike small" @click="showAll">Show all</button>
        <button v-else-if="notes.length" type="button" class="linklike small" @click="hideAll">Hide all</button>
      </div>
      <ul v-if="notes.length" class="notes-panel__list">
        <li v-for="n in notes" :key="n" :class="{ 'is-hidden': isHidden(n) }">
          <span>{{ n }}</span>
          <button v-if="isHidden(n)" type="button" class="linklike small" :aria-label="`Show again: ${n}`" @click="show(n)">Show</button>
          <button v-else type="button" class="linklike small" :aria-label="`Hide: ${n}`" @click="hide(n)">Hide</button>
        </li>
      </ul>
      <p v-else class="muted small">Nothing to tell right now.</p>
      <div class="notes-panel__foot">
        <button type="button" class="linklike small" @click="toOverview">Open the overview</button>
      </div>
    </div>
  </div>
</template>
