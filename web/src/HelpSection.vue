<script setup lang="ts">
import { computed, getCurrentInstance, inject, onBeforeUnmount, ref, useSlots } from 'vue'
import { HELP } from './help'

// A part of a form with an explanation (the help slot). In a HelpForm the
// explanation shows in the panel beside the form while the part is active,
// or under it after its ? on a narrow form; outside one, it shows under it.
const props = defineProps<{ title: string }>()
const ctx = inject(HELP, null)
const slots = useSlots()
const uid = getCurrentInstance()!.uid
const opened = ref(false)

const beside = computed(() => !!ctx && !ctx.narrow.value && !!ctx.target.value)
const active = computed(() => ctx?.active.value === uid)
const shown = computed(() => (!ctx ? true : beside.value ? active.value : opened.value))

function activate() {
  if (ctx && !ctx.narrow.value) ctx.active.value = uid
}
function toggle() {
  if (!ctx) return
  if (ctx.narrow.value) opened.value = !opened.value
  else ctx.active.value = uid
}
// A section that goes (a client removed) takes its help with it.
onBeforeUnmount(() => {
  if (ctx && ctx.active.value === uid) ctx.active.value = null
})
const label = computed(() => `What is ${props.title.toLowerCase()}?`)
</script>

<template>
  <div
    :class="[
      'relative grid min-w-0 gap-2.5',
      { 'before:absolute before:inset-y-0 before:-left-3.5 before:w-[3px] before:rounded-sm before:bg-primary': active && beside },
    ]"
    @focusin="activate"
    @pointerdown="activate"
  >
    <button
      v-if="ctx && slots.help"
      type="button"
      data-slot="help-toggle"
      class="absolute -top-0.5 right-0 z-10 grid size-5.5 place-items-center rounded-full border bg-card text-xs font-bold text-muted-foreground hover:border-primary hover:text-primary aria-expanded:border-primary aria-expanded:text-primary"
      :aria-expanded="shown"
      :aria-label="label"
      :title="label"
      @click="toggle"
    >
      ?
    </button>
    <slot />
    <Teleport v-if="shown && slots.help" :to="ctx?.target.value ?? 'body'" :disabled="!beside">
      <!-- help--inline stays as a hook for ChoiceDetail until that moves over. -->
      <div
        :class="[
          'grid min-w-0 gap-2.5 duration-150 animate-in fade-in-0 slide-in-from-bottom-1 motion-reduce:animate-none',
          { 'help--inline rounded-lg border bg-muted px-3.5 py-3 text-sm': ctx && !beside },
        ]"
      >
        <h3 v-if="beside" class="text-base font-semibold">{{ title }}</h3>
        <slot name="help" />
      </div>
    </Teleport>
  </div>
</template>
