<script setup lang="ts">
import { Plus, X } from '@lucide/vue'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { Checkbox } from '@/components/ui/checkbox'
import FormField from './components/FormField.vue'
import Notice from './components/Notice.vue'
import Segmented, { type SegmentedOption } from './components/Segmented.vue'
import { computed, getCurrentInstance, ref, watch } from 'vue'
import { describe, isPath, newService, portExtras, read, volumeExtras, write, type Compose, type Service } from './compose'
import { RESTART, TAG, tagKind } from './choices'
import ChoiceDetail from './ChoiceDetail.vue'
import ChoicePicker from './ChoicePicker.vue'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'
import ImageVersions from './ImageVersions.vue'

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

const MODES: SegmentedOption<'form' | 'text'>[] = [
  { value: 'form', label: 'Form' },
  { value: 'text', label: 'Text' },
]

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
  <div class="grid gap-5" @keydown.enter="(e) => (e.target as HTMLElement).tagName === 'INPUT' && e.preventDefault()">
    <div class="flex flex-wrap items-end gap-3">
      <Segmented :model-value="mode" :options="MODES" aria-label="Edit as" @update:model-value="setMode" />
      <span class="text-sm text-muted-foreground">
        {{ mode === 'form' ? 'Part by part. The compose file follows what you fill in.' : 'The compose file itself, in YAML.' }}
      </span>
    </div>

    <Notice v-if="mode === 'form' && readError" kind="warn">
      The form cannot read this file: {{ readError }}. Fix it in the text below; the form reads it again when you switch back.
    </Notice>

    <HelpForm v-if="mode === 'form' && compose">
      <template #intro>
        <p>An app is one or more services; each service is one container. The compose file follows what you fill in, and what the form does not show stays in it as it is.</p>
        <p class="text-muted-foreground">Add a service for an app that needs more than one container, such as a database next to it.</p>
      </template>
      <p v-if="compose.other.length" class="text-sm text-muted-foreground">
        Also in the file: {{ compose.other.join(', ') }}. The form leaves those as they are; the text shows them.
      </p>

      <section v-for="(s, i) in compose.services" :key="i" class="grid gap-5 rounded-lg border p-4">
        <HelpSection title="Service">
          <header class="flex flex-wrap items-end gap-3">
            <FormField label="Service">
              <Input v-model.trim="s.name" class="font-mono" spellcheck="false" aria-label="Service name" />
            </FormField>
            <span v-if="nameProblem(s)" class="text-sm text-bad">{{ nameProblem(s) }}</span>
            <Button v-if="compose.services.length > 1" variant="ghost" size="sm" type="button" @click="compose.services.splice(i, 1)">
              Remove service
            </Button>
          </header>
          <template #help>
            <p>The service's name is how the other services of this app reach it: a database service named db is at db:3306 for the app next to it.</p>
            <p class="text-muted-foreground">Letters, digits and _ . -.</p>
          </template>
        </HelpSection>
        <p v-if="s.other.length" class="text-sm text-muted-foreground">Also set for {{ s.name }}: {{ s.other.join(', ') }} (in the text).</p>

        <HelpSection title="Image">
          <FormField label="Image">
            <Input v-model.trim="s.image" class="font-mono" spellcheck="false" :disabled="!!s.build" placeholder="for example: lscr.io/linuxserver/jellyfin:latest" />
          </FormField>
          <p v-if="s.build" class="text-sm text-muted-foreground">Built from {{ s.build }}: change that in the text.</p>
          <ImageVersions v-else-if="s.image" :image="s.image" @set="(img) => (s.image = img)" />
          <template #help>
            <p>The app to run, as its documentation names it: name:version from Docker Hub or another registry.</p>
            <ChoiceDetail v-if="s.image && !s.build" :choice="tagChoice(s.image)" summary />
          </template>
        </HelpSection>

        <ChoicePicker v-model="s.restart" :topic="RESTART" label="Restart" :name="`restart-${uid}-${i}`" />

        <HelpSection title="Ports">
        <fieldset class="grid gap-2.5">
          <legend class="mb-2 text-sm font-medium">Ports</legend>
          <div v-for="(p, j) in s.ports" :key="j" class="flex flex-wrap items-center gap-2">
            <Input v-model.trim="p.host" class="w-28" inputmode="numeric" placeholder="on the NAS" aria-label="Port on the NAS" />
            <span class="text-muted-foreground" aria-hidden="true">→</span>
            <Input v-model.trim="p.container" class="w-28" inputmode="numeric" placeholder="in the app" aria-label="Port in the app" />
            <label class="flex items-center gap-2 text-sm"><Checkbox v-model="p.udp" /> UDP</label>
            <Button variant="ghost" size="icon" type="button" title="Remove" aria-label="Remove port" @click="s.ports.splice(j, 1)"><X /></Button>
            <span v-if="portClash(s, i, j)" class="basis-full text-sm text-bad">{{ portClash(s, i, j) }}</span>
            <span v-if="portExtras(p).length" class="basis-full text-sm text-muted-foreground">Also: <span class="font-mono">{{ portExtras(p).join(', ') }}</span></span>
          </div>
          <div v-if="s.keptPorts.length" class="text-sm text-muted-foreground">
            Kept as written, change these in the text:
            <ul class="mt-1 grid list-disc gap-0.5 pl-5">
              <li v-for="(k, j) in s.keptPorts" :key="j" class="font-mono">{{ describe(k) }}</li>
            </ul>
          </div>
          <Button variant="outline" size="sm" class="justify-self-start" type="button" @click="s.ports.push({ host: '', container: '', udp: false })"><Plus />Add port</Button>
        </fieldset>
          <template #help>
            <p>A port on the NAS, and the port the app listens on inside: its documentation says which. The app is then at http://this-nas:port.</p>
            <p class="text-muted-foreground">Each port on the NAS can be used by one app only. 127.0.0.1:8080 publishes it on the NAS itself only, for a proxy in front.</p>
          </template>
        </HelpSection>

        <HelpSection title="Folders">
        <fieldset class="grid gap-2.5">
          <legend class="mb-2 text-sm font-medium">Folders</legend>
          <div v-for="(v, j) in s.volumes" :key="j" class="flex flex-wrap items-center gap-2">
            <Input v-model.trim="v.host" class="min-w-40 flex-1 font-mono" :list="`folders-${uid}`" placeholder="on the NAS" aria-label="Folder on the NAS" />
            <span class="text-muted-foreground" aria-hidden="true">→</span>
            <Input v-model.trim="v.container" class="min-w-40 flex-1 font-mono" placeholder="in the app, e.g. /config" aria-label="Folder in the app" />
            <label class="flex items-center gap-2 text-sm"><Checkbox v-model="v.ro" /> read-only</label>
            <Button variant="ghost" size="icon" type="button" title="Remove" aria-label="Remove folder" @click="s.volumes.splice(j, 1)"><X /></Button>
            <span v-if="!v.host && v.container" class="basis-full text-sm text-muted-foreground">No folder on the NAS: Docker keeps this in a volume of its own.</span>
            <span v-else-if="v.host && !isPath(v.host)" class="basis-full text-sm text-muted-foreground">A Docker volume named {{ v.host }}, not a folder on the NAS.</span>
            <span v-if="volumeExtras(v).length" class="basis-full text-sm text-muted-foreground">Also: <span class="font-mono">{{ volumeExtras(v).join(', ') }}</span></span>
          </div>
          <div v-if="s.keptVolumes.length" class="text-sm text-muted-foreground">
            Kept as written, change these in the text:
            <ul class="mt-1 grid list-disc gap-0.5 pl-5">
              <li v-for="(k, j) in s.keptVolumes" :key="j" class="font-mono">{{ describe(k) }}</li>
            </ul>
          </div>
          <Button variant="outline" size="sm" class="justify-self-start" type="button" @click="s.volumes.push({ host: '', container: '', ro: false })"><Plus />Add folder</Button>
        </fieldset>
          <template #help>
            <p>A folder on the NAS, and where the app sees it. ./name is a folder next to the compose file; the suggestions are your datasets.</p>
            <p class="text-muted-foreground">What an app writes anywhere else is lost when its container is recreated, as Update does. Read-only keeps the app from changing what it only needs to read, such as your media.</p>
          </template>
        </HelpSection>

        <HelpSection title="Environment">
        <fieldset class="grid gap-2.5">
          <legend class="mb-2 text-sm font-medium">Environment</legend>
          <div v-for="(e, j) in s.env" :key="j" class="flex flex-wrap items-center gap-2">
            <Input v-model.trim="e.key" class="w-40 font-mono" placeholder="NAME" aria-label="Variable" spellcheck="false" />
            <span class="text-muted-foreground" aria-hidden="true">=</span>
            <Input v-model="e.value" class="min-w-40 flex-1 font-mono" placeholder="value" aria-label="Value" spellcheck="false" />
            <Button variant="ghost" size="icon" type="button" title="Remove" aria-label="Remove variable" @click="s.env.splice(j, 1)"><X /></Button>
          </div>
          <div class="flex flex-wrap items-end gap-3">
            <Button variant="outline" size="sm" type="button" @click="s.env.push({ key: '', value: '' })"><Plus />Add variable</Button>
            <Button v-if="zone && !s.env.some((e) => e.key === 'TZ')" variant="ghost" size="sm" type="button" @click="s.env.push({ key: 'TZ', value: zone })">
              Add time zone ({{ zone }})
            </Button>
          </div>
        </fieldset>
          <template #help>
            <p>Settings the app reads when it starts; its documentation lists them.</p>
            <p class="text-muted-foreground">Many images take TZ for the time zone, and PUID and PGID for the user that owns the files they write.</p>
          </template>
        </HelpSection>
      </section>

      <div>
        <Button variant="outline" size="sm" type="button" @click="addService"><Plus />Add service</Button>
      </div>
      <datalist :id="`folders-${uid}`">
        <option v-for="f in suggestions" :key="f" :value="f" />
      </datalist>
    </HelpForm>

    <Textarea v-else v-model="text" class="min-h-[60vh] font-mono text-xs/relaxed" spellcheck="false" aria-label="Compose file" />
  </div>
</template>
