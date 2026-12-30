<script setup lang="ts">
/**
 * Sign-in — Google account style card supporting self-hosted password sign-in
 * and optional email OTP (when SMTP/SES or dev mode is enabled on the server).
 */
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useAuthStore } from '../stores/auth'
import BrandLogo from '../components/BrandLogo.vue'
import PhotoIcon from '../components/PhotoIcon.vue'

const auth = useAuthStore()
const router = useRouter()
const email = ref('')
const password = ref('')
const code = ref('')
const mode = ref<'password' | 'otp'>('password')
const otpStep = ref<'email' | 'code'>('email')

const otpSupported = computed(() => {
  const info = auth.serverInfo
  return Boolean(info?.otpEmailEnabled || info?.devMode || info?.authMethods?.includes('otp'))
})

const passwordSupported = computed(() => {
  const info = auth.serverInfo
  return !info?.authMethods || info.authMethods.includes('password')
})

onMounted(async () => {
  const info = await auth.fetchServerInfo()
  if (info && !info.setupCompleted) {
    router.replace('/setup')
    return
  }
  if (info?.devMode && !info.authMethods?.includes('password')) {
    mode.value = 'otp'
  }
})

async function submitPassword() {
  try {
    await auth.loginWithPassword(email.value.trim().toLowerCase(), password.value)
    await router.push('/gallery')
  } catch {
    /* error shown from store */
  }
}

async function sendCode() {
  try {
    await auth.requestOtp(email.value.trim().toLowerCase())
    otpStep.value = 'code'
  } catch {
    /* error shown from store */
  }
}

async function verify() {
  try {
    await auth.verifyOtp(code.value.trim())
    await router.push('/gallery')
  } catch {
    /* error shown from store */
  }
}
</script>

<template>
  <main class="gp-auth">
    <div class="gp-auth-card">
      <div class="gp-auth-head">
        <BrandLogo />
        <h1>
          {{ mode === 'otp' && otpStep === 'code' ? 'Check your email' : 'Sign in' }}
        </h1>
        <p v-if="auth.serverInfo?.serverName" class="fp-server-chip">
          {{ auth.serverInfo.serverName }}
          <template v-if="auth.serverInfo.storageMode === 'local'"> · Local Drive</template>
          <template v-else-if="auth.serverInfo.storageMode === 's3'"> · S3 Storage</template>
        </p>
        <p>
          {{
            mode === 'otp' && otpStep === 'code'
              ? `We sent a sign-in code to ${auth.otpSentTo}.`
              : 'Sign in to access and back up your personal photo library.'
          }}
        </p>
      </div>

      <template v-if="mode === 'password'">
        <form @submit.prevent="submitPassword">
          <div class="gp-field">
            <label for="email">Email</label>
            <input
              id="email"
              v-model="email"
              type="email"
              required
              placeholder="you@example.com"
              autocomplete="email"
              autofocus
            />
          </div>
          <div class="gp-field">
            <label for="password">Password</label>
            <input
              id="password"
              v-model="password"
              type="password"
              required
              autocomplete="current-password"
            />
          </div>
          <div class="gp-auth-actions">
            <button
              v-if="otpSupported"
              type="button"
              class="gp-link-btn"
              @click="mode = 'otp'; otpStep = 'email'; auth.error = ''"
            >
              Use email code instead
            </button>
            <span v-else />
            <button class="gp-btn" type="submit" :disabled="auth.busy || !email || !password">
              {{ auth.busy ? 'Signing in…' : 'Sign in' }}
            </button>
          </div>
        </form>
      </template>

      <template v-else>
        <p v-if="otpStep === 'code' && auth.devCode" class="gp-status-line">
          <PhotoIcon name="info" :size="16" />
          Dev-mode code: <code class="gp-dev-code">{{ auth.devCode }}</code>
        </p>

        <form v-if="otpStep === 'email'" @submit.prevent="sendCode">
          <div class="gp-field">
            <label for="email">Email</label>
            <input
              id="email"
              v-model="email"
              type="email"
              required
              placeholder="you@example.com"
              autocomplete="email"
              autofocus
            />
          </div>
          <div class="gp-auth-actions">
            <button
              v-if="passwordSupported"
              type="button"
              class="gp-link-btn"
              @click="mode = 'password'; auth.error = ''"
            >
              Use password instead
            </button>
            <span v-else />
            <button class="gp-btn" type="submit" :disabled="auth.busy || !email">
              {{ auth.busy ? 'Sending…' : 'Send sign-in code' }}
            </button>
          </div>
        </form>

        <form v-else @submit.prevent="verify">
          <div class="gp-field">
            <label for="code">Sign-in code</label>
            <input
              id="code"
              v-model="code"
              inputmode="numeric"
              autocomplete="one-time-code"
              required
              autofocus
            />
          </div>
          <div class="gp-auth-actions">
            <button type="button" class="gp-link-btn" @click="otpStep = 'email'">
              Use a different email
            </button>
            <button class="gp-btn" type="submit" :disabled="auth.busy || !code">
              {{ auth.busy ? 'Verifying…' : 'Verify' }}
            </button>
          </div>
        </form>
      </template>

      <p v-if="auth.error" class="gp-error">{{ auth.error }}</p>

      <p class="gp-auth-note">
        Sign in to view your library, configure storage drives, and pair your mobile phone.
      </p>
    </div>
  </main>
</template>
