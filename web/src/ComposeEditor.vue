<script setup lang="ts">
import { computed, getCurrentInstance, ref, watch } from 'vue'
import { newService, read, write, type Compose, type Service } from './compose'
import { RESTART, TAG, tagKind } from './choices'
import ChoiceDetail from './ChoiceDetail.vue'
import ChoicePicker from './ChoicePicker.vue'
import Icon from './Icon.vue'

// A compose file, edited part by part in a form or as text: the user picks,
// and the choice is remembered. The text is what is saved; the form writes
// into it as you type and leaves what it does not show alone.
const props = defineProps<{
  usedPorts?: Record<string, string> // published port to the app that has it
  folders?: string[] // folders on the NAS to suggest: the datasets
}>()
const text = defineModel<string>({ required: true })

const uid = getCurrentInstance()?.uid ?? 0
const MODE_KEY = 'byonas-compose-mode'
const mode = ref<'form' | 'text'>(localStorage.getItem(MODE_KEY) === 'text' ? 'text' : 'form')
const compose = ref<Compose | null>(null)
const readError = ref('')
let written = '' // the text the form wrote last

const zone = Intl.DateTimeFormat().resolvedOptions().timeZone

function load() {
  const r = read(text.value)
  readError.value = r.error ?? ''
  compose.value = r.compose ?? null
  if (compose.value && !compose.value.services.length) compose.value.services.push(newService('app'))
  written = text.value
}

function setMode(m: 'form' | 'text') {
  mode.value = m
  localStorage.setItem(MODE_KEY, m)
  if (m === 'form') load()
}

if (mode.value === 'form') load()
// Another file was loaded: read it again.
watch(text, (t) => {
  if (mode.value === 'form' && t !== written) load()
})
// Every change in the form goes into the text at once.
watch(
  compose,
  (c) => {
    if (!c || mode.value !== 'form') return
    written = write(text.value, c)
    if (written !== text.value) text.value = written
  },
  { deep: true },
)

const tagChoice = (image: string) => TAG.choices.find((c) => c.value === tagKind(image))!

// The number after the last colon: 127.0.0.1:8080 publishes 8080.
const portOf = (host: string) => host.split(':').pop()?.trim() ?? ''

function portClash(s: Service, i: number, j: number): string {
  const p = s.ports[j]
  const port = portOf(p.host)
  if (!port) return ''
  if (props.usedPorts?.[port]) return `Port ${port} is used by ${props.usedPorts[port]}`
  const all = compose.value!.services.flatMap((x, si) => x.ports.map((q, qi) => ({ q, si, qi })))
  if (all.some(({ q, si, qi }) => (si !== i || qi !== j) && portOf(q.host) === port && q.udp === p.udp)) return `Port ${port} is named twice`
  return ''
}

function nameProblem(s: Service): string {
  if (!s.name) return 'A service needs a name.'
  if (!/^[a-zA-Z0-9][a-zA-Z0-9_.-]*$/.test(s.name)) return 'Use letters, digits, and _ . -'
  if (compose.value!.services.filter((x) => x.name === s.name).length > 1) return 'Two services with the same name.'
  return ''
}

function addService() {
  const names = new Set(compose.value!.services.map((s) => s.name))
  let n = 2
  while (names.has(`app${n}`)) n++
  compose.value!.services.push(newService(`app${n}`))
}

const suggestions = computed(() => ['./data', './config', ...(props.folders ?? [])])
</script>

<template>
  <!-- Enter in a field of the form must not submit the form around it. -->
  <div class="form-stack" @keydown.enter="(e) => (e.target as HTMLElement).tagName === 'INPUT' && e.preventDefault()">
    <div class="form-row">
      <div class="segmented" role="group" aria-label="Edit as">
        <button type="button" :aria-pressed="mode === 'form'" @click="setMode('form')">Form</button>
        <button type="button" :aria-pressed="mode === 'text'" @click="setMode('text')">Text</button>
      </div>
      <span class="muted small">
        {{ mode === 'form' ? 'Part by part. The compose file follows what you fill in.' : 'The compose file itself, in YAML.' }}
      </span>
    </div>

    <p v-if="mode === 'form' && readError" class="callout callout--warn">
      The form cannot read this file: {{ readError }}. Fix it in the text below; the form reads it again when you switch back.
    </p>

    <div v-if="mode === 'form' && compose" class="form-stack">
      <p v-if="compose.other.length" class="muted small">
        Also in the file: {{ compose.other.join(', ') }}. The form leaves those as they are; the text shows them.
      </p>

      <section v-for="(s, i) in compose.services" :key="i" class="svc">
        <header class="svc__head">
          <label class="field">
            Service
            <input v-model.trim="s.name" class="mono" spellcheck="false" aria-label="Service name" />
          </label>
          <span v-if="nameProblem(s)" class="small bad-text">{{ nameProblem(s) }}</span>
          <button v-if="compose.services.length > 1" type="button" class="ghost compact" @click="compose.services.splice(i, 1)">
            Remove service
          </button>
        </header>
        <p v-if="s.other.length" class="muted small">Also set for {{ s.name }}: {{ s.other.join(', ') }} (in the text).</p>

        <div class="picker">
          <label class="field">
            Image
            <input v-model.trim="s.image" class="mono" spellcheck="false" :disabled="!!s.build" placeholder="for example: lscr.io/linuxserver/jellyfin:latest" />
          </label>
          <p v-if="s.build" class="muted small">Built from {{ s.build }}: change that in the text.</p>
          <p v-else-if="!s.image" class="small muted">The app to run, as its documentation names it: name:version from Docker Hub or another registry.</p>
          <ChoiceDetail v-else :choice="tagChoice(s.image)" summary />
        </div>

        <ChoicePicker v-model="s.restart" :topic="RESTART" label="Restart" :name="`restart-${uid}-${i}`" />

        <fieldset class="picker">
          <legend>Ports</legend>
          <p class="muted small">
            A port on the NAS, and the port the app listens on inside (its documentation says which). The app is then at
            http://this-nas:port.
          </p>
          <div v-for="(p, j) in s.ports" :key="j" class="rowedit">
            <input v-model.trim="p.host" class="rowedit__port" inputmode="numeric" placeholder="on the NAS" aria-label="Port on the NAS" />
            <span class="muted" aria-hidden="true">→</span>
            <input v-model.trim="p.container" class="rowedit__port" inputmode="numeric" placeholder="in the app" aria-label="Port in the app" />
            <label class="check"><input v-model="p.udp" type="checkbox" /> UDP</label>
            <button type="button" class="icon-btn" title="Remove" aria-label="Remove port" @click="s.ports.splice(j, 1)"><Icon name="cross" /></button>
            <span v-if="portClash(s, i, j)" class="small bad-text">{{ portClash(s, i, j) }}</span>
          </div>
          <p v-if="s.keptPorts.length" class="muted small">{{ s.keptPorts.length }} more in long form, kept as they are (see the text).</p>
          <button type="button" class="compact" @click="s.ports.push({ host: '', container: '', udp: false })"><Icon name="plus" />Add port</button>
        </fieldset>

        <fieldset class="picker">
          <legend>Folders</legend>
          <p class="muted small">
            A folder on the NAS, and where the app sees it. ./name is a folder next to the compose file. What an app writes
            anywhere else is lost when its container is recreated, as Update does.
          </p>
          <div v-for="(v, j) in s.volumes" :key="j" class="rowedit">
            <input v-model.trim="v.host" class="rowedit__path mono" :list="`folders-${uid}`" placeholder="on the NAS" aria-label="Folder on the NAS" />
            <span class="muted" aria-hidden="true">→</span>
            <input v-model.trim="v.container" class="rowedit__path mono" placeholder="in the app, e.g. /config" aria-label="Folder in the app" />
            <label class="check"><input v-model="v.ro" type="checkbox" /> read-only</label>
            <button type="button" class="icon-btn" title="Remove" aria-label="Remove folder" @click="s.volumes.splice(j, 1)"><Icon name="cross" /></button>
            <span v-if="!v.host && v.container" class="small muted">No folder on the NAS: Docker keeps this in a volume of its own.</span>
          </div>
          <p v-if="s.keptVolumes.length" class="muted small">{{ s.keptVolumes.length }} more with special options, kept as they are (see the text).</p>
          <button type="button" class="compact" @click="s.volumes.push({ host: '', container: '', ro: false })"><Icon name="plus" />Add folder</button>
        </fieldset>

        <fieldset class="picker">
          <legend>Environment</legend>
          <p class="muted small">Settings the app reads when it starts; its documentation lists them.</p>
          <div v-for="(e, j) in s.env" :key="j" class="rowedit">
            <input v-model.trim="e.key" class="rowedit__key mono" placeholder="NAME" aria-label="Variable" spellcheck="false" />
            <span class="muted" aria-hidden="true">=</span>
            <input v-model="e.value" class="rowedit__path mono" placeholder="value" aria-label="Value" spellcheck="false" />
            <button type="button" class="icon-btn" title="Remove" aria-label="Remove variable" @click="s.env.splice(j, 1)"><Icon name="cross" /></button>
          </div>
          <div class="form-row">
            <button type="button" class="compact" @click="s.env.push({ key: '', value: '' })"><Icon name="plus" />Add variable</button>
            <button v-if="zone && !s.env.some((e) => e.key === 'TZ')" type="button" class="ghost compact" @click="s.env.push({ key: 'TZ', value: zone })">
              Add time zone ({{ zone }})
            </button>
          </div>
        </fieldset>
      </section>

      <div>
        <button type="button" class="compact" @click="addService"><Icon name="plus" />Add service</button>
        <span class="muted small"> for an app that needs more than one container, such as a database next to it.</span>
      </div>
      <datalist :id="`folders-${uid}`">
        <option v-for="f in suggestions" :key="f" :value="f" />
      </datalist>
    </div>

    <textarea v-else v-model="text" class="code" spellcheck="false" aria-label="Compose file" />
  </div>
</template>
