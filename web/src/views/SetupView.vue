<script setup lang="ts">
/**
 * First-run Setup Wizard for self-hosted Fusion Photos deployments.
 * Walks the owner through creating their admin account and choosing primary storage
 * (a local/portable hard drive or S3 bucket), then hands off to Vault creation.
 */
import { onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useAuthStore } from '../stores/auth'
import { API, type S3ConfigPayload, type StorageInfo } from '../lib/api'
import StorageConfigurator from '../components/StorageConfigurator.vue'
import PhotoIcon from '../components/PhotoIcon.vue'

const auth = useAuthStore()
const router = useRouter()

const step = ref<1 | 2 | 3>(1)
const serverName = ref('Fusion Photos Home Server')
const email = ref('')
const password = ref('')
const confirmPassword = ref('')

const storageMode = ref<'local' | 's3'>('local')
const localRoot = ref('')
const s3Config = ref<S3ConfigPayload>({
  endpoint: '',
  publicEndpoint: '',
  accessKey: '',
  secretKey: '',
  bucket: '',
  region: 'us-east-1',
  useSsl: true,
})
const testedInfo = ref<StorageInfo | null>(null)
const formError = ref('')

onMounted(async () => {
  const info = await auth.fetchServerInfo(true)
  if (info?.setupCompleted) {
    router.replace('/login')
    return
  }
  if (info?.serverName) {
    serverName.value = info.serverName
  }
  try {
    const st = await API.setupStatus()
    if (st.drives?.length && !localRoot.value) {
      const preferred =
        st.drives.find((d) => d.writable && d.kind === 'external') ??
        st.drives.find((d) => d.writable) ??
        st.drives[0]
      if (preferred) localRoot.value = preferred.suggestedPath
    }
  } catch {
    /* StorageConfigurator loads drives on mount too */
  }
})

function nextToStorage() {
  formError.value = ''
  if (!email.value.includes('@')) {
    formError.value = 'Enter a valid owner email address.'
    return
  }
  if (password.value.length < 10) {
    formError.value = 'Use at least 10 characters for your account password.'
    return
  }
  if (password.value !== confirmPassword.value) {
    formError.value = 'Passwords do not match.'
    return
  }
  step.value = 2
}

async function finishSetup() {
  formError.value = ''
  if (storageMode.value === 'local' && !localRoot.value.trim()) {
    formError.value = 'Select a local or portable drive folder.'
    return
  }
  if (
    storageMode.value === 's3' &&
    (!s3Config.value.endpoint || !s3Config.value.bucket || !s3Config.value.accessKey || !s3Config.value.secretKey)
  ) {
    formError.value = 'Fill in the S3 endpoint, bucket, access key, and secret key.'
    return
  }
  try {
    await auth.completeSetup({
      serverName: serverName.value.trim() || 'Fusion Photos Server',
      email: email.value.trim().toLowerCase(),
      password: password.value,
      storageMode: storageMode.value,
      localRoot: storageMode.value === 'local' ? localRoot.value.trim() : undefined,
      s3: storageMode.value === 's3' ? s3Config.value : undefined,
    })
    password.value = ''
    confirmPassword.value = ''
    step.value = 3
  } catch (e) {
    formError.value = e instanceof Error ? e.message : String(e)
  }
}
</script>

<template>
  <main class="gp-auth">
    <div class="gp-auth-card fp-setup-card">
      <div class="gp-auth-head">
        <PhotoIcon name="shield" :size="36" />
        <h1>Set up Fusion Photos</h1>
        <p>
          Host your personal photo library on this machine and access it from any browser — with
          optional automatic camera backup via the separate Fusion Photos Android app.
        </p>
      </div>

      <div class="fp-step-pills" aria-label="Setup steps">
        <span class="fp-step-pill" :class="{ active: step === 1, done: step > 1 }">
          1. Owner account
        </span>
        <span class="fp-step-pill" :class="{ active: step === 2, done: step > 2 }">
          2. Primary storage
        </span>
      </div>

      <form v-if="step === 1" @submit.prevent="nextToStorage">
        <div class="gp-field">
          <label for="srv-name">Server name</label>
          <input id="srv-name" v-model="serverName" placeholder="Mac Mini Home Server" required />
        </div>
        <div class="gp-field">
          <label for="owner-email">Owner email</label>
          <input
            id="owner-email"
            v-model="email"
            type="email"
            placeholder="you@example.com"
            autocomplete="email"
            required
          />
        </div>
        <div class="fp-two-col">
          <div class="gp-field">
            <label for="owner-pass">Password (≥ 10 chars)</label>
            <input
              id="owner-pass"
              v-model="password"
              type="password"
              autocomplete="new-password"
              required
            />
          </div>
          <div class="gp-field">
            <label for="owner-pass2">Confirm password</label>
            <input
              id="owner-pass2"
              v-model="confirmPassword"
              type="password"
              autocomplete="new-password"
              required
            />
          </div>
        </div>

        <p v-if="formError" class="gp-error">{{ formError }}</p>

        <div class="gp-auth-actions right">
          <button class="gp-btn" type="submit">Continue to storage →</button>
        </div>
      </form>

      <div v-else-if="step === 2">
        <StorageConfigurator
          :mode="storageMode"
          :local-root="localRoot"
          :s3="s3Config"
          @update:mode="storageMode = $event"
          @update:local-root="localRoot = $event"
          @update:s3="s3Config = $event"
          @tested="testedInfo = $event"
        />

        <p class="fp-muted" style="margin: 12px 0 0">
          Photos and videos are backed up directly inside a <code>Photos/</code> folder on your
          storage so you can open them anytime in Finder or File Explorer on any computer.
        </p>

        <p v-if="formError" class="gp-error">{{ formError }}</p>

        <div class="gp-auth-actions">
          <button type="button" class="gp-link-btn" :disabled="auth.busy" @click="step = 1">
            ← Back
          </button>
          <button type="button" class="gp-btn" :disabled="auth.busy" @click="finishSetup">
            {{ auth.busy ? 'Saving setup…' : 'Save & continue →' }}
          </button>
        </div>
      </div>

      <div v-else>
        <h2>Your Fusion Photos server is ready</h2>
        <p>To back up photos from your phone, make sure it is on the same Wi-Fi as this computer. Open the Android app and scan the pairing QR code.</p>
        <div class="gp-auth-actions">
          <button class="gp-btn tonal" @click="router.push('/gallery')">Open photo library</button>
          <button class="gp-btn" @click="router.push('/settings')">Connect my phone →</button>
        </div>
        <p class="fp-muted">Keep this computer running when you want to back up photos.</p>
      </div>

      <p v-if="step < 3" class="gp-auth-note">
        Your password signs you into this personal Fusion Photos server over LAN, Tailscale, or HTTPS.
      </p>
    </div>
  </main>
</template>
