<script setup lang="ts">
import { Button } from '@/components/ui/button'
import { SECTIONS, type Section } from './sections'

// The sections of byonas: in the sidebar on a wide screen, in the slide-out
// menu on a phone.

defineProps<{ current: string }>()
const emit = defineEmits<{ go: [page: Section] }>()
</script>

<template>
  <nav aria-label="Sections">
    <ul class="grid gap-0.5">
      <li v-for="s in SECTIONS" :key="s.id">
        <Button
          variant="ghost"
          :aria-current="current === s.id ? 'page' : undefined"
          class="h-10 w-full justify-start gap-3 px-3 text-muted-foreground aria-[current=page]:bg-accent aria-[current=page]:font-semibold aria-[current=page]:text-accent-foreground"
          @click="emit('go', s.id)"
        >
          <component :is="s.icon" class="size-4.5" aria-hidden="true" />
          {{ s.label }}
        </Button>
      </li>
    </ul>
  </nav>
</template>
