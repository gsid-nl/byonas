<script setup lang="ts">
import CloudSyncPage from './CloudSyncPage.vue'
import { useTab } from './nav'
import NextcloudPanel from './NextcloudPanel.vue'
import SubTabs from './SubTabs.vue'

// Cloud: Nextcloud, your own cloud on the NAS, and the sync with someone
// else's (Google Drive, Dropbox, OneDrive).
const emit = defineEmits<{ unauthorized: [] }>()
const tab = useTab('cloud', ['sync', 'nextcloud'] as const)
</script>

<template>
  <header class="page__head">
    <div>
      <h1>Cloud</h1>
      <p>
        Folders on the NAS kept in step with Google Drive, Dropbox or OneDrive, and Nextcloud: your own cloud, on the NAS
        itself.
      </p>
    </div>
  </header>

  <SubTabs
    page="cloud"
    :current="tab"
    :tabs="[
      { id: 'sync', label: 'Sync' },
      { id: 'nextcloud', label: 'Nextcloud' },
    ]"
  />

  <CloudSyncPage v-if="tab === 'sync'" @unauthorized="emit('unauthorized')" />
  <NextcloudPanel v-else @unauthorized="emit('unauthorized')" />
</template>
