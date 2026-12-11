<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { getSession, logout, Unauthorized } from './api'
import LoginForm from './LoginForm.vue'
import OverviewPage from './OverviewPage.vue'
import PasskeysPage from './PasskeysPage.vue'
import StoragePage from './StoragePage.vue'

// undefined while the session is being checked, null when logged out.
const user = ref<string | null | undefined>(undefined)
const error = ref('')
const page = ref<'overview' | 'storage' | 'passkeys'>('overview')

async function check() {
  try {
    user.value = (await getSession()).user
  } catch (e) {
    if (e instanceof Unauthorized) user.value = null
    else error.value = (e as Error).message
  }
}

function loggedIn(name: string) {
  user.value = name
  page.value = 'overview'
}

async function doLogout() {
  try {
    await logout()
  } finally {
    user.value = null
  }
}

onMounted(check)
</script>

<template>
  <p v-if="error" class="status status--down" role="alert">{{ error }}</p>
  <LoginForm v-else-if="user === null" @done="loggedIn" />
  <template v-else-if="user">
    <header class="top">
      <span class="brand">byonas</span>
      <nav>
        <button type="button" :class="['tab', { 'tab--on': page === 'overview' }]" @click="page = 'overview'">Overview</button>
        <button type="button" :class="['tab', { 'tab--on': page === 'storage' }]" @click="page = 'storage'">Storage</button>
        <button type="button" :class="['tab', { 'tab--on': page === 'passkeys' }]" @click="page = 'passkeys'">Passkeys</button>
      </nav>
      <span class="who">
        {{ user }}
        <button type="button" class="link" @click="doLogout">Log out</button>
      </span>
    </header>
    <OverviewPage v-if="page === 'overview'" @unauthorized="user = null" />
    <StoragePage v-else-if="page === 'storage'" @unauthorized="user = null" />
    <PasskeysPage v-else @unauthorized="user = null" />
  </template>
</template>
