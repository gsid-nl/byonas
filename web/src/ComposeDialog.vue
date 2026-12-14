<script setup lang="ts">
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import LogView from './components/LogView.vue'
import FormField from './components/FormField.vue'
import Notice from './components/Notice.vue'
import EditDialog from './EditDialog.vue'
import { computed, onMounted, ref } from 'vue'
import { createStack, getCompose, saveCompose, Unauthorized, type ImageInfo } from './api'
import { access } from './compose'
import ComposeEditor from './ComposeEditor.vue'

// The compose file of an app in a dialog: a new app, or the one of an app
// that exists. docker compose checks the file before it is saved. A new app
// started from an image shows what its documentation says about it, and
// the README's own compose file when it has one.

const props = defineProps<{
  name?: string
  dir?: string
  template: string
  usedPorts: Record<string, string>
  folders: string[]
  running?: boolean
  initialName?: string
  info?: ImageInfo | null
}>()
const emit = defineEmits<{ close: []; saved: [name: string]; apply: [name: string]; unauthorized: [] }>()

const appName = ref(props.initialName ?? '')
// Which start a new app from an image has: byonas's or the README's.
const start = ref<'image' | 'readme'>('image')
function useStart(s: 'image' | 'readme') {
  start.value = s
  content.value = s === 'readme' && props.info?.example ? props.info.example : props.template
}
const file = ref('')
const content = ref(props.name ? '' : props.template)
const loaded = ref(!props.name)
const error = ref('')
const busy = ref(false)
const saved = ref(false)
// What the file lets the app do on the NAS, checked as it is typed.
const reach = computed(() => (loaded.value ? access(content.value) : []))
const full = computed(() => reach.value.some((a) => a.full))

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

onMounted(async () => {
  if (!props.name) return
  try {
    const c = await getCompose(props.name)
    file.value = c.file
    content.value = c.content
    loaded.value = true
  } catch (e) {
    fail(e)
  }
})

async function save() {
  busy.value = true
  error.value = ''
  try {
    if (props.name) {
      await saveCompose(props.name, content.value)
      saved.value = true
      emit('saved', props.name)
    } else {
      await createStack(appName.value.trim(), content.value)
      emit('saved', appName.value.trim())
      emit('close')
    }
  } catch (e) {
    fail(e)
  } finally {
    busy.value = false
  }
}

function apply() {
  emit('apply', props.name!)
  emit('close')
}
</script>

<template>
  <EditDialog :title="name ? name : 'New app'" @close="emit('close')">
    <template v-if="name && file" #subtitle><span class="font-mono">{{ dir }}/{{ file }}</span></template>
    <template v-else-if="!name" #subtitle>A folder in /opt/stacks with a compose.yaml; it also works with plain docker compose.</template>
    <form class="grid gap-4 p-5" @submit.prevent="save">
      <div v-if="!name && info" class="grid gap-2 rounded-lg border bg-muted p-4 text-sm">
        <p v-if="info.description" class="line-clamp-4">{{ info.description }}</p>
        <p v-if="info.links.length" class="flex flex-wrap gap-x-4 gap-y-1">
          <a v-for="l in info.links" :key="l.url" :href="l.url" target="_blank" rel="noopener noreferrer" class="text-primary underline-offset-4 hover:underline">{{ l.label }}</a>
        </p>
        <p class="text-muted-foreground">
          <template v-if="info.docs === 'linuxserver'">Filled in from LinuxServer.io's description of this image; the optional parts are beside the form.</template>
          <template v-else-if="info.docs === 'readme'">Filled in from the image and its README; what the README explains is beside the form.</template>
          <template v-else>Filled in from what the image itself declares. Its documentation explains the rest: see the links.</template>
        </p>
        <div v-if="info.example" class="flex flex-wrap items-center gap-3">
          <span>The README has a compose file of its own.</span>
          <Button v-if="start === 'image'" variant="outline" size="sm" type="button" @click="useStart('readme')">Start from the README's example</Button>
          <Button v-else variant="outline" size="sm" type="button" @click="useStart('image')">Back to what byonas filled in</Button>
        </div>
      </div>
      <FormField v-if="!name" label="Name (also the folder in /opt/stacks)">
        <Input v-model="appName" required pattern="[a-z0-9][a-z0-9_\-]*" maxlength="63" placeholder="for example: jellyfin" spellcheck="false" />
      </FormField>
      <ComposeEditor v-if="loaded" v-model="content" :used-ports="usedPorts" :folders="folders" @update:model-value="saved = false" />
      <p v-else-if="!error" class="text-muted-foreground">Reading the compose file…</p>
      <Notice v-if="reach.length" :kind="full ? 'bad' : 'warn'">
        <p v-if="full">
          <strong>This app can take over the NAS.</strong> With the settings below it can do anything root can: read every file, change the system, start other
          containers. Only keep them for an app you trust that needs them.
        </p>
        <p v-else><strong>This app reaches beyond its own containers.</strong></p>
        <ul class="grid list-disc gap-0.5 pl-5">
          <li v-for="a in reach" :key="a.service + a.what">{{ a.service }} {{ a.what }}</li>
        </ul>
      </Notice>
      <LogView v-if="error" class="text-bad">{{ error }}</LogView>
      <Notice v-if="saved" kind="ok">
        Saved.<template v-if="running"> Running containers keep the old settings until the app is started again.</template>
        <div><Button variant="outline" size="sm" type="button" @click="apply">{{ running ? 'Apply now' : 'Start it' }}</Button></div>
      </Notice>
      <div class="flex flex-wrap items-end gap-3">
        <Button type="submit" :disabled="busy || !loaded">{{ busy ? 'Checking…' : name ? 'Save' : 'Create' }}</Button>
        <Button variant="ghost" type="button" @click="emit('close')">{{ saved ? 'Close' : 'Cancel' }}</Button>
        <span class="text-sm text-muted-foreground">docker compose checks the file first; a file it rejects is not saved.</span>
      </div>
    </form>
  </EditDialog>
</template>
