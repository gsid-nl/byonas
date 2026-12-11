<script setup lang="ts">
import { onMounted, ref, useId } from 'vue'
import Icon from './Icon.vue'

// A form in a modal dialog, shown as soon as it is mounted. Its slot is the
// <form class="modal__body">, which scrolls under the title. Closing it (the
// cross, Escape) emits close; the page then unmounts it.

defineProps<{ title: string; subtitle?: string }>()
const emit = defineEmits<{ close: [] }>()

const dialog = ref<HTMLDialogElement>()
const id = useId()
onMounted(() => dialog.value?.showModal())
</script>

<template>
  <dialog ref="dialog" class="modal modal--wide" :aria-labelledby="id" @close="emit('close')">
    <header class="modal__head">
      <div>
        <h2 :id="id">{{ title }}</h2>
        <p v-if="subtitle" class="muted small">{{ subtitle }}</p>
      </div>
      <button type="button" class="ghost compact" aria-label="Close" @click="dialog?.close()"><Icon name="cross" /></button>
    </header>
    <slot />
  </dialog>
</template>
