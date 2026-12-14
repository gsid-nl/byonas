<script setup lang="ts">
import { onBeforeUnmount, onMounted, provide, ref } from 'vue'
import { HELP } from './help'

// The fields on the left, and on the right one panel that explains the part
// you are in: entering a section, or pressing its ?, shows its help there,
// always in the same place. Where the form is too narrow for the panel, a ?
// opens the help under its section instead.
const root = ref<HTMLElement | null>(null)
const target = ref<HTMLElement | null>(null)
const active = ref<number | null>(null)
const narrow = ref(false)
provide(HELP, { active, target, narrow })

let observer: ResizeObserver | undefined
onMounted(() => {
  observer = new ResizeObserver(([e]) => (narrow.value = e.contentRect.width < 720))
  observer.observe(root.value!)
})
onBeforeUnmount(() => observer?.disconnect())
</script>

<template>
  <div ref="root" :class="['grid items-start gap-7', narrow ? 'grid-cols-1' : 'grid-cols-[minmax(0,1fr)_minmax(15rem,21rem)]']">
    <div class="grid min-w-0 gap-5"><slot /></div>
    <!-- helpform__aside stays as a hook for ChoiceDetail until that moves over. -->
    <aside ref="target" :class="['helpform__aside sticky top-4 min-h-28 rounded-lg border bg-muted p-4 text-sm', { hidden: narrow }]" aria-live="polite">
      <div v-if="active === null" class="grid gap-2.5">
        <slot name="intro" />
        <p class="text-xs text-muted-foreground">Click a part of the form, or its ?, to see what it means and what each choice costs.</p>
      </div>
    </aside>
  </div>
</template>
