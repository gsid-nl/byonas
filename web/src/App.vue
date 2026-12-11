<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { getSession, logout, Unauthorized } from './api'
import LoginForm from './LoginForm.vue'
import OverviewPage from './OverviewPage.vue'

// undefined while the session is being checked, null when logged out.
const user = ref<string | null | undefined>(undefined)
const error = ref('')

async function check() {
  try {
    user.value = (await getSession()).user
  } catch (e) {
    if (e instanceof Unauthorized) user.value = null
    else error.value = (e as Error).message
  }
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
  <LoginForm v-else-if="user === null" @done="user = $event" />
  <OverviewPage v-else-if="user" :user="user" @logout="doLogout" @unauthorized="user = null" />
</template>
