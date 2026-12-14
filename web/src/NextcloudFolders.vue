<script setup lang="ts">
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
</script>

<template>
  <EditDialog title="NAS folders in Nextcloud" subtitle="Folders of the NAS, shown in Nextcloud as External storage" @close="emit('close')">
    <div class="modal__body">
      <p v-if="!folders && !error" class="muted">Asking Nextcloud…</p>
      <table v-else-if="folders && folders.length" class="apps nc-folders">
        <thead>
          <tr>
            <th scope="col">In Nextcloud</th>
            <th scope="col">Folder on the NAS</th>
            <th scope="col">Who</th>
            <th scope="col">Nextcloud may</th>
            <th scope="col"><span class="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="f in folders" :key="f.path">
            <td>
              {{ f.name || '–' }}
              <span v-if="!f.id" class="sub">mounted, but Nextcloud does not list it: take it away and add it again</span>
            </td>
            <td class="mono small">{{ f.path }}</td>
            <td>{{ f.everyone ? 'everyone' : (f.groups ?? []).join(', ') }}</td>
            <td :class="{ 'bad-text': f.access === 'none' }" :title="`group ${f.group}`">{{ ACCESS[f.access] }}</td>
            <td class="num">
              <button type="button" class="ghost compact" :disabled="!!busy" @click="remove(f)">{{ busy === f.path ? 'Taking away…' : 'Take away' }}</button>
            </td>
          </tr>
        </tbody>
      </table>
      <p v-else-if="folders" class="muted">No NAS folders in Nextcloud yet.</p>

      <form @submit.prevent="add">
        <HelpForm>
          <HelpSection title="Folder">
            <div class="form-row">
              <label class="field grow">
                Folder on the NAS
                <input v-model.trim="form.path" class="mono" list="nc-folders" required pattern="/.+" placeholder="for example: /tank/media" spellcheck="false" />
              </label>
              <label class="field">
                Name in Nextcloud
                <input v-model.trim="form.name" required maxlength="64" pattern="[A-Za-z0-9][A-Za-z0-9 _.\-]*" @input="named = true" />
              </label>
            </div>
            <datalist id="nc-folders">
              <option v-for="f in suggestions" :key="f" :value="f" />
            </datalist>
            <template #help>
              <p>The suggestions are your shares and datasets. Files changed over SMB or NFS show in Nextcloud the next time someone opens the folder.</p>
              <p>
                byonas changes no permissions. Nextcloud joins the folder's group, so it may write where that group may write, and only reads the rest.
                To let it write in a folder that is read only now, give its group write access (<span class="mono">chmod -R g+w</span>).
              </p>
              <p>
                What Nextcloud makes there belongs to www-data and may be changed by its group. Give the folder the setgid bit
                (<span class="mono">chmod g+s</span>) and new files get the folder's own group, so your housemates can change them over SMB too.
              </p>
            </template>
          </HelpSection>
          <HelpSection title="Who">
            <fieldset class="field">
              <legend>Who sees it in Nextcloud</legend>
              <label class="check"><input v-model="form.everyone" type="radio" :value="true" /> Everyone</label>
              <label class="check"><input v-model="form.everyone" type="radio" :value="false" /> Only Nextcloud's admins</label>
            </fieldset>
            <template #help>
              <p>Everyone with a Nextcloud account sees the folder, or only the admin group: for a folder with your own papers, say.</p>
            </template>
          </HelpSection>
          <pre v-if="error" class="error console">{{ error }}</pre>
          <div class="form-row">
            <button type="submit" class="primary" :disabled="!!busy || !folders">{{ busy === 'add' ? 'Adding…' : 'Add to Nextcloud' }}</button>
            <button type="button" class="ghost" @click="emit('close')">Close</button>
            <span class="muted small">Nextcloud restarts to mount it: a few seconds without it.</span>
          </div>
        </HelpForm>
      </form>
    </div>
  </EditDialog>
</template>
