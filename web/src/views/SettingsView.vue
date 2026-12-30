<script setup lang="ts">
/**
 * Server & Account Settings: inspect/change primary storage (local/portable drives or S3),
 * generate Android QR pairing codes, configure optional SMTP/SES email OTP, and manage recovery keys.
 */
import { computed, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { API, type AuthConfigPayload, type S3ConfigPayload, type StorageInfo } from '../lib/api'
import { convertLegacyEncryptedAssets, type MigrationProgress } from '../lib/migrate'
import { useAuthStore } from '../stores/auth'
import { useCatalogStore } from '../stores/catalog'
import { formatBytes } from '../lib/format'
import GpShell from '../components/GpShell.vue'
import StorageConfigurator from '../components/StorageConfigurator.vue'
import MobileConnectCard from '../components/MobileConnectCard.vue'
import PhotoIcon from '../components/PhotoIcon.vue'

const auth = useAuthStore()
const catalog = useCatalogStore()
const router = useRouter()

const loading = ref(true)
const loadError = ref('')
const isAdmin = ref(true)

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
const savingStorage = ref(false)
const storageMsg = ref('')
const storageErr = ref('')
const liveStorage = ref<StorageInfo | null>(null)

const serverName = ref('')
const authForm = reactive<AuthConfigPayload>({
  devMode: false,
  smtpHost: '',
  smtpPort: 587,
  smtpUser: '',
  smtpPass: '',
  smtpFrom: '',
  smtpUseTls: false,
  sesEnabled: false,
  sesRegion: 'us-east-1',
  sesFrom: '',
})
const savingAuth = ref(false)
const authMsg = ref('')
const authErr = ref('')

const migrating = ref(false)
const migrationProgress = ref<MigrationProgress | null>(null)
const migrationMsg = ref('')
const migrationErr = ref('')

const encryptedAssetsOnServer = computed(() => catalog.backupStatus?.encryptedAssets ?? 0)
const showLegacyMigrationSection = computed(() => encryptedAssetsOnServer.value > 0)

async function loadConfig() {
  loading.value = true
  loadError.value = ''
  try {
    const [info, me] = await Promise.all([auth.fetchServerInfo(true), API.me().catch(() => null)])
    if (me) {
      auth.userId = me.userId
      auth.email = me.email
      auth.role = me.role ?? ''
      auth.hasVault = Boolean(me.hasVault)
    }
    liveStorage.value = info?.storage ?? null
    await catalog.loadLocal()
    await catalog.sync(auth.vaultKey)
    await catalog.refreshBackupStatus()
    const cfg = await API.adminGetConfig()
    isAdmin.value = true
    serverName.value = cfg.serverName
    storageMode.value = cfg.server.storageMode === 's3' ? 's3' : 'local'
    localRoot.value = cfg.localRoot || ''
    s3Config.value = {
      endpoint: cfg.s3.endpoint || '',
      publicEndpoint: cfg.s3.publicEndpoint || '',
      accessKey: '',
      secretKey: '',
      bucket: cfg.s3.bucket || '',
      region: cfg.s3.region || 'us-east-1',
      useSsl: cfg.s3.useSsl,
      replicaBucket: cfg.s3.replicaBucket || '',
    }
    authForm.devMode = cfg.auth.devMode
    authForm.smtpHost = cfg.auth.smtpHost || ''
    authForm.smtpPort = cfg.auth.smtpPort || 587
    authForm.smtpUser = cfg.auth.smtpUser || ''
    authForm.smtpFrom = cfg.auth.smtpFrom || ''
    authForm.smtpUseTls = cfg.auth.smtpUseTls
    authForm.sesEnabled = cfg.auth.sesEnabled
    authForm.sesRegion = cfg.auth.sesRegion || 'us-east-1'
    authForm.sesFrom = cfg.auth.sesFrom || ''
  } catch (e) {
    const msg = e instanceof Error ? e.message : String(e)
    if (msg.includes('administrator') || msg.includes('forbidden')) {
      isAdmin.value = false
    } else {
      loadError.value = msg
    }
  } finally {
    loading.value = false
  }
}

async function saveStorage() {
  savingStorage.value = true
  storageMsg.value = ''
  storageErr.value = ''
  try {
    const res = await API.adminUpdateStorage(
      storageMode.value === 'local'
        ? { storageMode: 'local', localRoot: localRoot.value }
        : { storageMode: 's3', s3: s3Config.value },
    )
    auth.serverInfo = res.server
    liveStorage.value = res.server.storage
    storageMsg.value = `Primary storage updated (${res.server.storage.location}).`
  } catch (e) {
    storageErr.value = e instanceof Error ? e.message : String(e)
  } finally {
    savingStorage.value = false
  }
}

async function saveAuth() {
  savingAuth.value = true
  authMsg.value = ''
  authErr.value = ''
  try {
    const res = await API.adminUpdateAuth({
      serverName: serverName.value.trim(),
      auth: { ...authForm },
    })
    auth.serverInfo = res.server
    authMsg.value = 'Server & sign-in settings saved.'
  } catch (e) {
    authErr.value = e instanceof Error ? e.message : String(e)
  } finally {
    savingAuth.value = false
  }
}

async function convertLegacyEncrypted() {
  if (!auth.vaultKey) {
    await router.push('/unlock?next=/settings')
    return
  }
  migrating.value = true
  migrationErr.value = ''
  migrationMsg.value = ''
  migrationProgress.value = null
  try {
    await catalog.loadLocal()
    await catalog.sync(auth.vaultKey)
    const res = await convertLegacyEncryptedAssets({
      assets: catalog.visibleAssets,
      vaultKey: auth.vaultKey,
      onProgress: (p) => {
        migrationProgress.value = p
      },
    })
    await catalog.sync(auth.vaultKey)
    await catalog.refreshBackupStatus()
    if (res.failed > 0) {
      migrationErr.value = `Converted ${res.converted} of ${res.total}; ${res.failed} failed (${res.errors[0] ?? 'unknown error'}).`
    } else {
      migrationMsg.value = `Converted all ${res.converted} encrypted photos to standard readable files in Photos/.`
    }
  } catch (e) {
    migrationErr.value = e instanceof Error ? e.message : String(e)
  } finally {
    migrating.value = false
  }
}

onMounted(loadConfig)
</script>

<template>
  <GpShell :searchable="false">
    <div class="gp-export fp-settings">
      <h1>Server &amp; Mobile Sync</h1>
      <p class="lede">
        Manage where your photos are stored, configure optional email sign-in codes, or pair the
        optional Android companion app over Tailscale or Wi-Fi. All photos and videos are stored
        directly in a readable <code>Photos/</code> folder on your drive.
      </p>

      <section class="gp-export-card">
        <h2>
          <PhotoIcon name="smartphone" :size="18" />
          Connect Android App (Optional Companion)
        </h2>
        <MobileConnectCard />
      </section>

      <section v-if="showLegacyMigrationSection || migrationMsg" class="gp-export-card">
        <h2>
          <PhotoIcon name="lock" :size="18" />
          Convert Older Encrypted Photos
        </h2>
        <p v-if="encryptedAssetsOnServer > 0" class="fp-muted" style="margin: 0 0 12px">
          {{ encryptedAssetsOnServer }} earlier photo{{ encryptedAssetsOnServer === 1 ? ' was' : 's were' }}
          backed up when encryption was turned on. Unlock them with your existing vault passphrase to
          view them and convert them into normal readable files under <code>Photos/</code>.
        </p>
        <div v-if="encryptedAssetsOnServer > 0" class="gp-export-actions">
          <button
            v-if="!auth.vaultKey"
            class="gp-btn"
            type="button"
            @click="router.push('/unlock?next=/settings')"
          >
            Unlock existing vault
          </button>
          <button
            v-else
            class="gp-btn"
            type="button"
            :disabled="migrating"
            @click="convertLegacyEncrypted"
          >
            {{
              migrating && migrationProgress
                ? `Converting ${migrationProgress.done}/${migrationProgress.total}…`
                : `Convert ${encryptedAssetsOnServer} photos to Photos/`
            }}
          </button>
        </div>
        <p v-if="migrationMsg" class="fp-test-ok">{{ migrationMsg }}</p>
        <p v-if="migrationErr" class="gp-error">{{ migrationErr }}</p>
      </section>

      <template v-if="!loading && isAdmin">

        <section class="gp-export-card">
          <h2>
            <PhotoIcon name="hard_drive" :size="18" />
            Primary Storage
          </h2>
          <div v-if="liveStorage" class="fp-storage-banner" :class="{ bad: !liveStorage.available }">
            <div>
              <strong>{{ liveStorage.mode === 'local' ? 'Local / Portable Drive' : 'S3 Bucket' }}</strong>
              <span> · {{ liveStorage.location }}</span>
              <span v-if="liveStorage.freeBytes">
                · {{ formatBytes(liveStorage.freeBytes) }} free
              </span>
            </div>
            <span class="fp-tag" :class="liveStorage.available ? 'ok' : 'warn'">
              {{ liveStorage.available ? 'Online' : liveStorage.error || 'Unavailable' }}
            </span>
          </div>

          <StorageConfigurator
            :mode="storageMode"
            :local-root="localRoot"
            :s3="s3Config"
            allow-keep-s3-secrets
            @update:mode="storageMode = $event"
            @update:local-root="localRoot = $event"
            @update:s3="s3Config = $event"
          />

          <div class="gp-export-actions" style="margin-top: 16px">
            <button class="gp-btn" type="button" :disabled="savingStorage" @click="saveStorage">
              {{ savingStorage ? 'Saving…' : 'Save storage settings' }}
            </button>
          </div>
          <p v-if="storageMsg" class="fp-test-ok">{{ storageMsg }}</p>
          <p v-if="storageErr" class="gp-error">{{ storageErr }}</p>
        </section>

        <section class="gp-export-card">
          <h2>Server Identity &amp; Optional Email OTP</h2>
          <div class="gp-field">
            <label for="cfg-srv-name">Server name</label>
            <input id="cfg-srv-name" v-model="serverName" />
          </div>

          <div class="fp-two-col">
            <div class="gp-field">
              <label for="smtp-host">SMTP Host (optional)</label>
              <input id="smtp-host" v-model="authForm.smtpHost" placeholder="smtp.gmail.com" />
            </div>
            <div class="gp-field">
              <label for="smtp-port">SMTP Port</label>
              <input id="smtp-port" v-model.number="authForm.smtpPort" type="number" placeholder="587" />
            </div>
          </div>
          <div class="fp-two-col">
            <div class="gp-field">
              <label for="smtp-user">SMTP Username</label>
              <input id="smtp-user" v-model="authForm.smtpUser" />
            </div>
            <div class="gp-field">
              <label for="smtp-pass">SMTP Password</label>
              <input
                id="smtp-pass"
                v-model="authForm.smtpPass"
                type="password"
                placeholder="(leave blank to keep existing)"
              />
            </div>
          </div>
          <div class="gp-field">
            <label for="smtp-from">From Email</label>
            <input id="smtp-from" v-model="authForm.smtpFrom" placeholder="photos@yourdomain.com" />
          </div>
          <label class="gp-check">
            <input v-model="authForm.devMode" type="checkbox" />
            Echo dev OTP codes on screen (for private local/LAN testing only)
          </label>

          <div class="gp-export-actions" style="margin-top: 16px">
            <button class="gp-btn" type="button" :disabled="savingAuth" @click="saveAuth">
              {{ savingAuth ? 'Saving…' : 'Save server settings' }}
            </button>
          </div>
          <p v-if="authMsg" class="fp-test-ok">{{ authMsg }}</p>
          <p v-if="authErr" class="gp-error">{{ authErr }}</p>
        </section>
      </template>

      <p v-if="loadError" class="gp-error">{{ loadError }}</p>
    </div>
  </GpShell>
</template>
