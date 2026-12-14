<script setup lang="ts">
import { Button } from '@/components/ui/button'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { Input } from '@/components/ui/input'
import FormField from './components/FormField.vue'
import LogView from './components/LogView.vue'
import { onMounted, ref, watch } from 'vue'
import {
  addNextcloudFolder,
  getDatasets,
  getNextcloudFolders,
  getShares,
  getSmb,
  removeNextcloudFolder,
  Unauthorized,
  type NextcloudFolder,
} from './api'
import EditDialog from './EditDialog.vue'
import HelpForm from './HelpForm.vue'
import HelpSection from './HelpSection.vue'

// NAS folders in Nextcloud: what is there, and adding or taking one away.
// Nextcloud restarts for each change, to mount the folder.

const emit = defineEmits<{ close: []; changed: []; unauthorized: [] }>()

const folders = ref<NextcloudFolder[] | null>(null)
const suggestions = ref<string[]>([])
const form = ref({ path: '', name: '', everyone: true })
const named = ref(false) // the name was typed, not taken from the path
const error = ref('')
const busy = ref('')

function fail(e: unknown) {
  if (e instanceof Unauthorized) emit('unauthorized')
  else error.value = (e as Error).message
}

async function load() {
  try {
    folders.value = await getNextcloudFolders()
  } catch (e) {
    fail(e)
  }
}

onMounted(async () => {
  load()
  // The shares first, then the datasets: the folders people use already.
  const [nfs, smb, ds] = await Promise.all([getShares().catch(() => null), getSmb().catch(() => null), getDatasets().catch(() => [])])
  const all = [...(nfs?.exports ?? []).map((e) => e.path), ...(smb?.shares ?? []).map((s) => s.path), ...ds.filter((d) => d.mounted && d.mountpoint).map((d) => d.mountpoint!)]
  suggestions.value = [...new Set(all)]
})

// The name in Nextcloud follows the folder until it is typed.
watch(
  () => form.value.path,
  (p) => {
    if (named.value) return
    const base = p.replace(/\/+$/, '').split('/').pop() ?? ''
    form.value.name = base ? base[0].toUpperCase() + base.slice(1) : ''
  },
)

const ACCESS: Record<string, string> = { write: 'read and write', read: 'read only', none: 'no access' }

async function add() {
  error.value = ''
  busy.value = 'add'
  try {
    await addNextcloudFolder({ path: form.value.path, name: form.value.name, everyone: form.value.everyone })
    form.value = { path: '', name: '', everyone: true }
    named.value = false
    emit('changed')
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

async function remove(f: NextcloudFolder) {
  error.value = ''
  busy.value = f.path
  try {
    await removeNextcloudFolder(f.path)
    emit('changed')
    await load()
  } catch (e) {
    fail(e)
  } finally {
    busy.value = ''
  }
}

// On a phone each folder is a block: name and Take away on top.
const ROW = 'max-md:grid max-md:grid-cols-[minmax(0,1fr)_auto] max-md:items-center max-md:gap-x-3 max-md:gap-y-1 max-md:py-3 max-md:[&>td]:p-0!'
</script>

<template>
  <EditDialog title="NAS folders in Nextcloud" subtitle="Folders of the NAS, shown in Nextcloud as External storage" @close="emit('close')">
    <div class="grid gap-5 p-5">
      <p v-if="!folders && !error" class="text-muted-foreground">Asking Nextcloud…</p>
      <Table v-else-if="folders && folders.length" class="max-md:block">
        <TableHeader class="max-md:hidden">
          <TableRow>
            <TableHead class="w-44">In Nextcloud</TableHead>
            <TableHead>Folder on the NAS</TableHead>
            <TableHead class="w-36">Who</TableHead>
            <TableHead class="w-36">Nextcloud may</TableHead>
            <TableHead class="w-32"><span class="sr-only">Actions</span></TableHead>
          </TableRow>
        </TableHeader>
        <TableBody class="max-md:block">
          <TableRow v-for="f in folders" :key="f.path" :class="ROW">
            <TableCell class="whitespace-normal">
              <span class="font-semibold">{{ f.name || '–' }}</span>
              <span v-if="!f.id" class="block text-xs text-muted-foreground">mounted, but Nextcloud does not list it: take it away and add it again</span>
            </TableCell>
            <TableCell class="font-mono text-sm break-all whitespace-normal max-md:col-span-2">{{ f.path }}</TableCell>
            <TableCell class="max-md:col-span-2"><span class="text-muted-foreground md:hidden">Who </span>{{ f.everyone ? 'everyone' : (f.groups ?? []).join(', ') }}</TableCell>
            <TableCell :class="['max-md:col-span-2', { 'text-bad': f.access === 'none' }]" :title="`group ${f.group}`">
              <span class="text-muted-foreground md:hidden">May </span>{{ ACCESS[f.access] }}
            </TableCell>
            <TableCell class="text-right max-md:col-start-2 max-md:row-start-1 max-md:justify-self-end">
              <Button variant="ghost" size="sm" type="button" :disabled="!!busy" @click="remove(f)">{{ busy === f.path ? 'Taking away…' : 'Take away' }}</Button>
            </TableCell>
          </TableRow>
        </TableBody>
      </Table>
      <p v-else-if="folders" class="text-muted-foreground">No NAS folders in Nextcloud yet.</p>

      <form @submit.prevent="add">
        <HelpForm>
          <HelpSection title="Folder">
            <div class="flex flex-wrap items-end gap-3">
              <FormField class="min-w-48 flex-1" label="Folder on the NAS">
                <Input v-model.trim="form.path" class="font-mono" list="nc-folders" required pattern="/.+" placeholder="for example: /tank/media" spellcheck="false" />
              </FormField>
              <FormField label="Name in Nextcloud">
                <Input v-model.trim="form.name" required maxlength="64" pattern="[A-Za-z0-9][A-Za-z0-9 _.\-]*" @input="named = true" />
              </FormField>
            </div>
            <datalist id="nc-folders">
              <option v-for="f in suggestions" :key="f" :value="f" />
            </datalist>
            <template #help>
              <p>The suggestions are your shares and datasets. Files changed over SMB or NFS show in Nextcloud the next time someone opens the folder.</p>
              <p>
                byonas changes no permissions. Nextcloud joins the folder's group, so it may write where that group may write, and only reads the rest.
                To let it write in a folder that is read only now, give its group write access (<span class="font-mono">chmod -R g+w</span>).
              </p>
              <p>
                What Nextcloud makes there belongs to www-data and may be changed by its group. Give the folder the setgid bit
                (<span class="font-mono">chmod g+s</span>) and new files get the folder's own group, so your housemates can change them over SMB too.
              </p>
            </template>
          </HelpSection>
          <HelpSection title="Who">
            <fieldset>
              <legend class="mb-2 text-sm font-medium">Who sees it in Nextcloud</legend>
              <RadioGroup :model-value="form.everyone ? 'all' : 'admins'" class="gap-2.5" @update:model-value="form.everyone = $event === 'all'">
                <label class="flex items-center gap-2 text-sm"><RadioGroupItem value="all" /> Everyone</label>
                <label class="flex items-center gap-2 text-sm"><RadioGroupItem value="admins" /> Only Nextcloud's admins</label>
              </RadioGroup>
            </fieldset>
            <template #help>
              <p>Everyone with a Nextcloud account sees the folder, or only the admin group: for a folder with your own papers, say.</p>
            </template>
          </HelpSection>
          <LogView v-if="error" class="text-bad">{{ error }}</LogView>
          <div class="flex flex-wrap items-end gap-3">
            <Button type="submit" :disabled="!!busy || !folders">{{ busy === 'add' ? 'Adding…' : 'Add to Nextcloud' }}</Button>
            <Button variant="ghost" type="button" @click="emit('close')">Close</Button>
            <span class="text-sm text-muted-foreground">Nextcloud restarts to mount it: a few seconds without it.</span>
          </div>
        </HelpForm>
      </form>
    </div>
  </EditDialog>
</template>
