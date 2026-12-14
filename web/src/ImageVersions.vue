<script setup lang="ts">
import { Button } from '@/components/ui/button'
import Notice from './components/Notice.vue'
import { onBeforeUnmount, ref, watch } from 'vue'
import { getImageVersions, type ImageVersions } from './api'

// Under an image name: whether it is pinned and to what, whether its tag
// has moved on since, and the newer versions. Each choice changes the name;
// Save and Update then pull it.
const props = defineProps<{ image: string }>()
const emit = defineEmits<{ set: [image: string] }>()

const info = ref<ImageVersions | null>(null)
const error = ref('')
const loading = ref(false)
const picking = ref('')
let timer: ReturnType<typeof setTimeout> | undefined
let asked = ''

const short = (d: string) => d.replace(/^sha256:/, '').slice(0, 12)

async function look(image: string) {
  asked = image
  loading.value = true
  error.value = ''
  try {
    const v = await getImageVersions(image)
    if (asked === image) info.value = v
  } catch (e) {
    if (asked === image) {
      info.value = null
      error.value = (e as Error).message
    }
  } finally {
    if (asked === image) loading.value = false
  }
}

// Ask once typing has stopped.
watch(
  () => props.image,
  (image) => {
    clearTimeout(timer)
    info.value = null
    error.value = ''
    if (!image || !/^[a-zA-Z0-9][a-zA-Z0-9._/:@-]*$/.test(image) || image.endsWith(':') || image.endsWith('@')) return
    timer = setTimeout(() => look(image), 700)
  },
  { immediate: true },
)
onBeforeUnmount(() => clearTimeout(timer))

const tagName = (v: ImageVersions) => v.tag || 'latest'
const withTag = (v: ImageVersions, tag: string) => `${v.repo}:${tag}`

// A newer version: for a pinned image, pinned again to that version's digest.
async function pick(v: ImageVersions, tag: string) {
  if (!v.digest) return emit('set', withTag(v, tag))
  picking.value = tag
  try {
    const n = await getImageVersions(withTag(v, tag))
    emit('set', n.current ? `${withTag(v, tag)}@${n.current}` : withTag(v, tag))
  } catch {
    emit('set', withTag(v, tag))
  } finally {
    picking.value = ''
  }
}
</script>

<template>
  <div class="grid gap-2 text-sm">
    <p v-if="loading" class="text-muted-foreground">Asking the registry about this image…</p>
    <p v-else-if="error" class="text-muted-foreground">The registry could not be asked: {{ error }}</p>
    <template v-else-if="info">
      <p v-if="info.digest">
        Pinned: version <span class="font-mono">{{ tagName(info) }}</span> at digest <span class="font-mono" :title="info.digest">{{ short(info.digest) }}</span>.
        The digest names one exact image, so it never changes by itself.
      </p>
      <p v-else>
        Version <span class="font-mono">{{ tagName(info) }}</span>, not pinned: Update pulls whatever {{ tagName(info) }} points to then.
      </p>

      <p v-if="info.current_error" class="text-muted-foreground">The registry did not say what {{ tagName(info) }} points to now: {{ info.current_error }}</p>
      <Notice v-else-if="info.digest && info.current && info.current !== info.digest" kind="warn">
        <p>{{ tagName(info) }} now points to a newer image (<span class="font-mono" :title="info.current">{{ short(info.current) }}</span>) than the one pinned.</p>
        <div class="flex flex-wrap items-end gap-3">
          <Button variant="outline" size="sm" type="button" @click="emit('set', `${withTag(info, tagName(info))}@${info.current}`)">Pin to the newer image</Button>
          <Button variant="ghost" size="sm" type="button" @click="emit('set', withTag(info, tagName(info)))">Drop the pin, follow {{ tagName(info) }}</Button>
        </div>
      </Notice>
      <p v-else-if="info.digest && info.current" class="text-muted-foreground">That is still the image {{ tagName(info) }} points to.</p>
      <p v-else-if="info.current">
        <Button variant="link" class="h-auto p-0" type="button" @click="emit('set', `${withTag(info, tagName(info))}@${info.current}`)">Pin it to the image it is now</Button>
        <span class="text-muted-foreground"> (<span class="font-mono">{{ short(info.current) }}</span>), so nothing changes until you change it here.</span>
      </p>

      <p v-if="info.tags_error" class="text-muted-foreground">The registry did not list its versions: {{ info.tags_error }}</p>
      <div v-else-if="info.newer.length" class="flex flex-wrap items-center gap-2">
        <span>Newer versions:</span>
        <Button variant="outline" size="sm" class="font-mono" v-for="t in info.newer" :key="t" type="button" :disabled="!!picking" @click="pick(info, t)">
          {{ picking === t ? '…' : t }}
        </Button>
      </div>
      <p v-else-if="info.tag && /^v?\d/.test(info.tag)" class="text-muted-foreground">No newer version than {{ info.tag }} at the registry.</p>
    </template>
  </div>
</template>
