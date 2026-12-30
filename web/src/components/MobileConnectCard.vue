<script setup lang="ts">
/**
 * Displays the server's reachable Tailscale/LAN URLs and generates a short-lived QR code
 * so the Android app can connect and pair in one scan without typing credentials.
 */
import { computed, onMounted, ref } from 'vue'
import QRCode from 'qrcode'
import { API } from '../lib/api'
import { useAuthStore } from '../stores/auth'
import PhotoIcon from './PhotoIcon.vue'

const auth = useAuthStore()

const selectedUrl = ref('')
const pairingCode = ref('')
const expiresAt = ref('')
const qrDataUrl = ref('')
const busy = ref(false)
const err = ref('')
const copied = ref('')

function isLoopback(value: string) {
  try {
    const host = new URL(value).hostname
    return host === 'localhost' || host.startsWith('127.') || host === '[::1]' || host === '0.0.0.0'
  } catch {
    return true
  }
}

const urls = computed(() => {
  const list = (auth.serverInfo?.suggestedUrls ?? []).filter((url) => !isLoopback(url))
  const origin = window.location.origin
  if (!isLoopback(origin) && !list.includes(origin)) {
    list.unshift(origin)
  } else if (isLoopback(origin)) {
    // A phone on the same home Wi-Fi can use the computer's LAN address without
    // installing a VPN. Keep any Tailscale addresses available as alternatives.
    list.sort((a, b) => Number(new URL(a).hostname.startsWith('100.')) - Number(new URL(b).hostname.startsWith('100.')))
  }
  return list
})

const pairUri = computed(() => {
  const base = selectedUrl.value || urls.value[0] || ''
  if (!base || !pairingCode.value || isLoopback(base)) return ''
  const u = new URL('fusionphotos://pair')
  u.searchParams.set('url', base)
  u.searchParams.set('code', pairingCode.value)
  if (auth.email) u.searchParams.set('email', auth.email)
  return u.toString()
})

async function renderQr() {
  if (!pairUri.value) {
    qrDataUrl.value = ''
    return
  }
  qrDataUrl.value = await QRCode.toDataURL(pairUri.value, { margin: 1, width: 196 })
}

async function generateCode() {
  busy.value = true
  err.value = ''
  try {
    if (!selectedUrl.value && urls.value.length > 0) {
      selectedUrl.value = urls.value[0]
    }
    if (isLoopback(selectedUrl.value)) {
      err.value = 'Enter a server address your phone can reach, or connect this computer to your home network.'
      return
    }
    const res = await API.createPairingCode()
    pairingCode.value = res.code
    expiresAt.value = res.expiresAt
    await renderQr()
  } catch (e) {
    err.value = e instanceof Error ? e.message : String(e)
  } finally {
    busy.value = false
  }
}

async function selectUrl(u: string) {
  selectedUrl.value = u
  await renderQr()
}

async function copyText(label: string, val: string) {
  let ok = false
  if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(val)
      ok = true
    } catch {
      ok = false
    }
  }
  if (!ok && typeof document !== 'undefined') {
    const ta = document.createElement('textarea')
    ta.value = val
    ta.setAttribute('readonly', '')
    ta.style.position = 'fixed'
    ta.style.opacity = '0'
    document.body.appendChild(ta)
    ta.select()
    try {
      ok = document.execCommand('copy')
    } catch {
      ok = false
    } finally {
      document.body.removeChild(ta)
    }
  }
  if (ok) {
    copied.value = label
    err.value = ''
    setTimeout(() => {
      if (copied.value === label) copied.value = ''
    }, 2000)
  } else {
    err.value = 'Could not copy automatically — select the text and copy manually.'
  }
}

onMounted(async () => {
  await auth.fetchServerInfo()
  if (urls.value.length > 0) selectedUrl.value = urls.value[0]
  await generateCode()
})
</script>

<template>
  <div class="fp-connect-card">
    <div class="fp-connect-left">
      <div class="fp-connect-urls">
        <label class="fp-small-label">Reachable server addresses (Tailscale / LAN)</label>
        <div class="fp-url-pills">
          <button
            v-for="u in urls"
            :key="u"
            type="button"
            class="fp-dir-chip"
            :class="{ active: selectedUrl === u }"
            @click="selectUrl(u)"
          >
            {{ u }}
          </button>
        </div>
        <div class="fp-inline-input" style="margin-top: 8px">
          <input v-model="selectedUrl" placeholder="http://100.x.y.z:8080" @input="renderQr" />
          <button type="button" class="gp-btn tonal" @click="copyText('url', selectedUrl)">
            <PhotoIcon name="copy" :size="16" />
            {{ copied === 'url' ? 'Copied' : 'Copy URL' }}
          </button>
        </div>
      </div>

      <ol class="fp-connect-steps">
        <li>Optional: install the separate <strong>Fusion Photos</strong> Android companion app on your phone (not required for web use).</li>
        <li>Make sure your phone is on the same Wi-Fi or connected to your <strong>Tailscale</strong> tailnet.</li>
        <li>Scan this QR code in the app (or enter the server URL &amp; sign in with your password).</li>
        <li>Try a photo backup to check that your phone can save to your chosen storage.</li>
      </ol>

      <div class="fp-pair-actions">
        <button type="button" class="gp-btn tonal" :disabled="busy" @click="generateCode">
          <PhotoIcon name="qr_code" :size="16" />
          {{ busy ? 'Generating…' : 'New pairing QR' }}
        </button>
        <button
          v-if="pairingCode"
          type="button"
          class="gp-link-btn"
          @click="copyText('pair', pairUri)"
        >
          {{ copied === 'pair' ? 'Pairing link copied ✓' : 'Copy pairing link' }}
        </button>
      </div>
      <p v-if="err" class="gp-error">{{ err }}</p>
    </div>

    <div class="fp-connect-qr">
      <img v-if="qrDataUrl" :src="qrDataUrl" alt="Android quick-pair QR code" width="196" height="196" />
      <div v-else class="fp-qr-placeholder">QR loading…</div>
      <span class="fp-muted">Single-use · expires in 10 min</span>
    </div>
  </div>
</template>
