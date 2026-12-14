<script setup lang="ts">
import { Search, Star } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import FormField from './components/FormField.vue'
import Notice from './components/Notice.vue'
import EditDialog from './EditDialog.vue'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { searchImages, Unauthorized, type ImageInfo, type SearchHit } from './api'
import { appName, askable, imageInfo, starter } from './imagedocs'

// A new app starts from an image: search Docker Hub and LinuxServer.io (or
// type an image's whole name), and byonas reads the image's settings and
// its documentation into a first compose file. The compose dialog then
// opens with it, the documentation beside each field.

const props = defineProps<{ usedPorts: Record<string, string> }>()
const emit = defineEmits<{
  close: []
  pick: [p: { name: string; template: string; info: ImageInfo | null }]
  blank: []
  unauthorized: []
}>()

const query = ref('')
const hits = ref<SearchHit[] | null>(null)
const notes = ref<string[]>([])
const error = ref('')
const searching = ref(false)
const reading = ref('') // the image being read after a pick
let timer: ReturnType<typeof setTimeout> | undefined
let asked = ''

const SOURCE: Record<SearchHit['source'], string> = {
  official: 'Docker official image',
  linuxserver: 'LinuxServer.io',
  dockerhub: 'Docker Hub',
  name: 'As typed',
}

const compact = new Intl.NumberFormat(undefined, { notation: 'compact', maximumFractionDigits: 1 })
const pulls = (h: SearchHit) => (h.source === 'linuxserver' ? `${compact.format(h.pulls)} pulls a month` : `${compact.format(h.pulls)} pulls`)

// A whole image name typed: offered as it is, ahead of the hits.
const typed = computed(() => {
  const q = query.value.trim()
  return (q.includes('/') || q.includes(':')) && askable(q) && !hits.value?.some((h) => h.image === q) ? q : ''
})

async function search(q: string) {
  asked = q
  searching.value = true
  error.value = ''
  try {
    const r = await searchImages(q)
    if (asked !== q) return
    hits.value = r.hits
    notes.value = [r.hub_error, r.lsio_error].filter((x): x is string => !!x)
  } catch (e) {
    if (e instanceof Unauthorized) return emit('unauthorized')
    if (asked === q) error.value = (e as Error).message
  } finally {
    if (asked === q) searching.value = false
  }
}

watch(query, (q) => {
  clearTimeout(timer)
  q = q.trim()
  if (q.length < 2) {
    hits.value = null
    return
  }
  timer = setTimeout(() => search(q), 500)
})
onBeforeUnmount(() => clearTimeout(timer))

const zone = Intl.DateTimeFormat().resolvedOptions().timeZone

async function pick(image: string) {
  reading.value = image
  error.value = ''
  const name = appName(image)
  try {
    const info = await imageInfo(image)
    emit('pick', { name, template: starter(info, { name, usedPorts: props.usedPorts, zone }), info })
  } catch (e) {
    if (e instanceof Unauthorized) return emit('unauthorized')
    // Not readable: the image alone, the form does the rest.
    emit('pick', { name, template: `services:\n  ${name}:\n    image: ${image}\n    restart: unless-stopped\n`, info: null })
  } finally {
    reading.value = ''
  }
}
</script>

<template>
  <EditDialog title="New app" @close="emit('close')">
    <template #subtitle>Start from an image: byonas reads its settings and its documentation and fills in the compose file.</template>
    <div class="grid gap-4 p-5">
      <FormField label="Image">
        <div class="relative">
          <Search class="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
          <Input
            v-model="query"
            class="pl-9"
            type="search"
            autofocus
            spellcheck="false"
            placeholder="a name or a few words, such as jellyfin; or a whole name, such as ghcr.io/home-assistant/home-assistant:stable"
          />
        </div>
      </FormField>
      <p class="text-sm text-muted-foreground">
        Searches Docker Hub and LinuxServer.io. An image on another registry, such as ghcr.io, is found by its whole name.
      </p>

      <p v-if="searching && !hits" class="text-muted-foreground">Searching…</p>
      <Notice v-if="error" kind="bad">{{ error }}</Notice>
      <Notice v-for="n in notes" :key="n" kind="warn">Not searched: {{ n }}</Notice>

      <ul v-if="typed || hits?.length" :class="['divide-y rounded-lg border transition-opacity', { 'opacity-60': searching }]">
        <li v-if="typed">
          <button type="button" class="grid w-full gap-1 px-4 py-3 text-left hover:bg-muted disabled:opacity-60" :disabled="!!reading" @click="pick(typed)">
            <span class="font-mono font-semibold break-all">{{ typed }}</span>
            <span class="text-sm text-muted-foreground">{{ reading === typed ? 'Reading the image and its documentation…' : 'Use this image, as typed.' }}</span>
          </button>
        </li>
        <li v-for="h in hits ?? []" :key="h.image">
          <button type="button" class="grid w-full gap-1 px-4 py-3 text-left hover:bg-muted disabled:opacity-60" :disabled="!!reading" @click="pick(h.image)">
            <span class="flex flex-wrap items-baseline gap-x-3 gap-y-1">
              <span class="font-mono font-semibold break-all">{{ h.image }}</span>
              <span class="text-xs text-muted-foreground">{{ SOURCE[h.source] }}</span>
              <span class="ml-auto flex items-center gap-3 text-xs text-muted-foreground">
                <span v-if="h.stars" class="flex items-center gap-1"><Star class="size-3" aria-hidden="true" />{{ compact.format(h.stars) }}</span>
                <span v-if="h.pulls">{{ pulls(h) }}</span>
              </span>
            </span>
            <span v-if="reading === h.image" class="text-sm text-muted-foreground">Reading the image and its documentation…</span>
            <span v-else-if="h.description" class="line-clamp-2 text-sm text-muted-foreground">{{ h.description }}</span>
          </button>
        </li>
      </ul>
      <p v-else-if="hits && !searching" class="text-muted-foreground">No image found for “{{ query.trim() }}”.</p>

      <div class="flex flex-wrap items-center gap-3 border-t pt-4">
        <Button variant="outline" type="button" @click="emit('blank')">Start from an empty compose file</Button>
        <Button variant="ghost" type="button" @click="emit('close')">Cancel</Button>
      </div>
    </div>
  </EditDialog>
</template>
