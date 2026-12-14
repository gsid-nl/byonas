<script setup lang="ts">
import CloudSyncPage from './CloudSyncPage.vue'
import { useTab } from './nav'
import NextcloudPanel from './NextcloudPanel.vue'
import SubTabs from './SubTabs.vue'
import PageHead from './components/PageHead.vue'

// Cloud: Nextcloud, your own cloud on the NAS, and the sync with someone
// else's (Google Drive, Dropbox, OneDrive).
const emit = defineEmits<{ unauthorized: [] }>()
const tab = useTab('cloud', ['sync', 'nextcloud'] as const)
</script>

<template>
  <PageHead title="Cloud">
    <p class="text-muted-foreground">Folders on the NAS kept in step with Google Drive, Dropbox or OneDrive, and Nextcloud: your own cloud, on the NAS itself.</p>
  </PageHead>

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
