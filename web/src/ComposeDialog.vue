<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { createStack, getCompose, saveCompose, Unauthorized } from './api'
import { access } from './compose'
import ComposeEditor from './ComposeEditor.vue'
import Icon from './Icon.vue'

// The compose file of an app in a dialog: a new app, or the one of an app
// that exists. docker compose checks the file before it is saved.

const props = defineProps<{ name?: string; dir?: string; template: string; usedPorts: Record<string, string>; folders: string[]; running?: boolean }>()
const emit = defineEmits<{ close: []; saved: [name: string]; apply: [name: string]; unauthorized: [] }>()

const dialog = ref<HTMLDialogElement | null>(null)
const appName = ref('')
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
  dialog.value?.showModal()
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
      dialog.value?.close()
    }
  } catch (e) {
    fail(e)
  } finally {
    busy.value = false
  }
}

function apply() {
  emit('apply', props.name!)
  dialog.value?.close()
}
</script>

<template>
  <dialog ref="dialog" class="modal modal--wide" aria-labelledby="compose-title" @close="emit('close')">
    <header class="modal__head">
      <div>
        <h2 id="compose-title">{{ name ? name : 'New app' }}</h2>
        <p v-if="name && file" class="muted small mono">{{ dir }}/{{ file }}</p>
        <p v-else-if="!name" class="muted small">A folder in /opt/stacks with a compose.yaml; it also works with plain docker compose.</p>
      </div>
      <button type="button" class="ghost compact" aria-label="Close" @click="dialog?.close()"><Icon name="cross" /></button>
    </header>
    <form class="modal__body" @submit.prevent="save">
      <label v-if="!name" class="field">
        Name (also the folder in /opt/stacks)
        <input v-model="appName" required pattern="[a-z0-9][a-z0-9_\-]*" maxlength="63" placeholder="for example: jellyfin" spellcheck="false" />
      </label>
      <ComposeEditor v-if="loaded" v-model="content" :used-ports="usedPorts" :folders="folders" @update:model-value="saved = false" />
      <p v-else-if="!error" class="muted">Reading the compose file…</p>
      <div v-if="reach.length" :class="['callout', 'callout--stack', full ? 'callout--bad' : 'callout--warn']">
        <p v-if="full">
          <strong>This app can take over the NAS.</strong> With the settings below it can do anything root can: read every file, change the system, start other
          containers. Only keep them for an app you trust that needs them.
        </p>
        <p v-else><strong>This app reaches beyond its own containers.</strong></p>
        <ul class="access">
          <li v-for="a in reach" :key="a.service + a.what">{{ a.service }} {{ a.what }}</li>
        </ul>
      </div>
      <pre v-if="error" class="error console">{{ error }}</pre>
      <p v-if="saved" class="callout callout--ok">
        Saved.<template v-if="running"> Running containers keep the old settings until the app is started again.</template>
        <button type="button" class="compact" @click="apply">{{ running ? 'Apply now' : 'Start it' }}</button>
      </p>
      <div class="form-row">
        <button type="submit" class="primary" :disabled="busy || !loaded">{{ busy ? 'Checking…' : name ? 'Save' : 'Create' }}</button>
        <button type="button" class="ghost" @click="dialog?.close()">{{ saved ? 'Close' : 'Cancel' }}</button>
        <span class="muted small">docker compose checks the file first; a file it rejects is not saved.</span>
      </div>
    </form>
  </dialog>
</template>
