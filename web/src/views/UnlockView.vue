<script setup lang="ts">
/**
 * Unlock an existing legacy vault to view or convert older encrypted photos into
 * standard readable files.
 */
import { onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useAuthStore } from '../stores/auth'
import { API, getToken } from '../lib/api'
import PhotoIcon from '../components/PhotoIcon.vue'

const auth = useAuthStore()
const route = useRoute()
const router = useRouter()
const nextPath =
  typeof route.query.next === 'string' && route.query.next.startsWith('/')
    ? route.query.next
    : '/gallery'

const passphrase = ref('')
const recoveryKeyInput = ref('')
const useRecovery = ref(false)
const noVaultFound = ref(false)

onMounted(async () => {
  auth.error = ''
  try {
    const { wrapped } = await API.getVault()
    auth.hasVault = Boolean(wrapped)
    noVaultFound.value = !wrapped
  } catch {
    /* submit handles expired/network errors explicitly */
  }
})

async function submit() {
  auth.error = ''
  try {
    if (useRecovery.value) {
      if (await auth.recoverWithKey(recoveryKeyInput.value)) {
        router.push(nextPath)
      } else if (!getToken()) {
        router.push('/login')
      }
    } else {
      if (await auth.unlockVault(passphrase.value)) {
        router.push(nextPath)
      } else if (!getToken()) {
        router.push('/login')
      }
    }
  } catch (e) {
    auth.error = e instanceof Error ? e.message : String(e)
  }
}
</script>

<template>
  <main class="gp-auth">
    <div class="gp-auth-card">
      <div class="gp-auth-head">
        <PhotoIcon name="lock" :size="36" />
        <h1>Unlock older encrypted photos</h1>
        <p>
          Enter your existing vault passphrase to view earlier encrypted photos and convert them to
          standard readable files in <code>Photos/</code>.
        </p>
      </div>

      <p v-if="noVaultFound" class="gp-error">
        No legacy encryption vault exists for this account.
      </p>

      <form v-else @submit.prevent="submit">
        <div v-if="!useRecovery" class="gp-field">
          <label for="passphrase">Existing vault passphrase</label>
          <input
            id="passphrase"
            v-model="passphrase"
            type="password"
            autocomplete="current-password"
            required
            autofocus
          />
        </div>
        <div v-else class="gp-field">
          <label for="recovery-key">Recovery key</label>
          <input
            id="recovery-key"
            v-model="recoveryKeyInput"
            placeholder="aaaa1aaa-…-zzzz9zzz"
            required
            autofocus
          />
        </div>

        <div class="gp-auth-actions">
          <button
            type="button"
            class="gp-link-btn"
            @click="useRecovery = !useRecovery"
          >
            {{ useRecovery ? 'Use vault passphrase instead' : 'Use recovery key' }}
          </button>
          <button class="gp-btn" type="submit" :disabled="auth.busy">
            {{ auth.busy ? 'Unlocking…' : 'Unlock photos' }}
          </button>
        </div>

        <p v-if="auth.error" class="gp-error">{{ auth.error }}</p>
      </form>

      <p class="gp-auth-note">
        <RouterLink :to="nextPath">← Back to {{ nextPath === '/settings' ? 'Settings' : 'Gallery' }}</RouterLink>
      </p>
    </div>
  </main>
</template>
