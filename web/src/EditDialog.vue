<script setup lang="ts">
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'

// A form in a modal dialog, open as soon as it is mounted. The title stays in
// view and the slot scrolls under it. Closing it (the cross, Escape, a click
// beside it) emits close; the page then unmounts it. On a phone it fills the
// screen. The subtitle slot takes a line with markup in it; mono sets the
// title in the code font, for a name such as an interface; narrow keeps it
// at reading width, for settings rather than a form with tables.
defineProps<{ title: string; subtitle?: string; mono?: boolean; narrow?: boolean }>()
const emit = defineEmits<{ close: [] }>()
</script>

<template>
  <Dialog :open="true" @update:open="(o: boolean) => o || emit('close')">
    <DialogContent
      :class="[
        'flex max-h-[calc(100dvh-2rem)] flex-col gap-0 overflow-hidden p-0 max-sm:h-dvh max-sm:max-h-dvh max-sm:max-w-full max-sm:rounded-none',
        narrow ? 'sm:max-w-[min(48rem,96vw)]' : 'sm:max-w-[min(84rem,96vw)]',
      ]"
    >
      <DialogHeader class="border-b px-5 py-4 pr-12">
        <DialogTitle :class="['text-lg font-semibold break-all', { 'font-mono': mono }]">{{ title }}</DialogTitle>
        <DialogDescription :class="{ 'sr-only': !subtitle && !$slots.subtitle }"
          ><slot name="subtitle">{{ subtitle || title }}</slot></DialogDescription
        >
      </DialogHeader>
      <div class="min-h-0 flex-1 overflow-y-auto"><slot /></div>
    </DialogContent>
  </Dialog>
</template>
