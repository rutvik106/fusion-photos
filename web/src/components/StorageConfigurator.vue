<script setup lang="ts">
/**
 * Shared primary-storage configurator used by both the initial Setup Wizard and Settings.
 * Lets users pick a local/portable hard drive (with live drive detection and folder
 * browsing) or an S3-compatible bucket, while leaving room for future cloud providers.
 */
import { onMounted, reactive, ref, watch } from 'vue'
import {
  API,
  type BrowseResult,
  type HostDrive,
  type S3ConfigPayload,
  type StorageInfo,
} from '../lib/api'
import { formatBytes } from '../lib/format'
import PhotoIcon from './PhotoIcon.vue'

const props = withDefaults(
  defineProps<{
    mode: 'local' | 's3'
    localRoot: string
    s3?: Partial<S3ConfigPayload>
    allowKeepS3Secrets?: boolean
  }>(),
  { mode: 'local', localRoot: '', allowKeepS3Secrets: false },
)

const emit = defineEmits<{
  (e: 'update:mode', value: 'local' | 's3'): void
  (e: 'update:localRoot', value: string): void
  (e: 'update:s3', value: S3ConfigPayload): void
  (e: 'tested', value: StorageInfo | null): void
}>()

const drives = ref<HostDrive[]>([])
const drivesLoading = ref(false)
const drivesError = ref('')

const browserOpen = ref(false)
const browsing = ref<BrowseResult | null>(null)
const browseError = ref('')
const newFolderName = ref('')
const creatingFolder = ref(false)

const testing = ref(false)
const testResult = ref<StorageInfo | null>(null)
const testError = ref('')

const s3Form = reactive<S3ConfigPayload>({
  endpoint: props.s3?.endpoint ?? '',
  publicEndpoint: props.s3?.publicEndpoint ?? '',
  accessKey: props.s3?.accessKey ?? '',
  secretKey: props.s3?.secretKey ?? '',
  bucket: props.s3?.bucket ?? '',
  region: props.s3?.region || 'us-east-1',
  useSsl: props.s3?.useSsl ?? true,
  replicaBucket: props.s3?.replicaBucket ?? '',
  replicaEndpoint: props.s3?.replicaEndpoint ?? '',
  replicaAccessKey: props.s3?.replicaAccessKey ?? '',
  replicaSecretKey: props.s3?.replicaSecretKey ?? '',
  replicaRegion: props.s3?.replicaRegion ?? 'us-west-2',
})

watch(
  s3Form,
  () => {
    testResult.value = null
    emit('tested', null)
    emit('update:s3', { ...s3Form })
  },
  { deep: true, immediate: true },
)

async function loadDrives() {
  drivesLoading.value = true
  drivesError.value = ''
  try {
    const res = await API.setupDrives()
    drives.value = res.drives ?? []
    if (!props.localRoot && drives.value.length > 0) {
      const preferred =
        drives.value.find((d) => d.writable && d.kind === 'external') ??
        drives.value.find((d) => d.writable) ??
        drives.value[0]
      if (preferred) {
        emit('update:localRoot', preferred.suggestedPath)
      }
    }
  } catch (e) {
    drivesError.value = e instanceof Error ? e.message : String(e)
  } finally {
    drivesLoading.value = false
  }
}

async function openBrowser(targetPath: string) {
  browserOpen.value = true
  browseError.value = ''
  try {
    browsing.value = await API.setupBrowse(targetPath)
  } catch (e) {
    browseError.value = e instanceof Error ? e.message : String(e)
  }
}

function selectDrive(drive: HostDrive) {
  testResult.value = null
  testError.value = ''
  emit('tested', null)
  emit('update:localRoot', drive.suggestedPath)
  void openBrowser(drive.path)
}

function useCurrentBrowseFolder() {
  if (!browsing.value) return
  const base = browsing.value.path.replace(/\/+$/, '') || '/'
  const suggested = base === '/' ? '/FusionPhotos' : `${base}/FusionPhotos`
  emit('update:localRoot', suggested)
  testResult.value = null
  testError.value = ''
  emit('tested', null)
}

function selectSubdir(dirPath: string) {
  emit('update:localRoot', dirPath)
  testResult.value = null
  testError.value = ''
  emit('tested', null)
  void openBrowser(dirPath)
}

async function createFolder() {
  if (!browsing.value || !newFolderName.value.trim()) return
  creatingFolder.value = true
  browseError.value = ''
  try {
    const res = await API.setupMkdir(browsing.value.path, newFolderName.value.trim())
    newFolderName.value = ''
    emit('update:localRoot', res.path)
    await openBrowser(res.path)
  } catch (e) {
    browseError.value = e instanceof Error ? e.message : String(e)
  } finally {
    creatingFolder.value = false
  }
}

async function testConnection() {
  testing.value = true
  testResult.value = null
  testError.value = ''
  emit('tested', null)
  try {
    const res = await API.setupTestStorage(
      props.mode === 'local'
        ? { storageMode: 'local', localRoot: props.localRoot }
        : { storageMode: 's3', s3: { ...s3Form } },
    )
    testResult.value = res.storage
    emit('tested', res.storage)
  } catch (e) {
    testError.value = e instanceof Error ? e.message : String(e)
  } finally {
    testing.value = false
  }
}

function kindLabel(kind: HostDrive['kind']): string {
  switch (kind) {
    case 'external':
      return 'Portable / External drive'
    case 'internal':
      return 'Internal disk'
    case 'network':
      return 'Network mount'
    default:
      return 'Folder'
  }
}

onMounted(() => {
  void loadDrives()
})
</script>

<template>
  <div class="fp-storage-cfg">
    <div class="fp-provider-grid" role="radiogroup" aria-label="Primary storage provider">
      <button
        type="button"
        class="fp-provider-card"
        :class="{ active: mode === 'local' }"
        @click="emit('update:mode', 'local')"
      >
        <div class="fp-provider-head">
          <PhotoIcon name="hard_drive" :size="22" />
          <span class="fp-provider-title">Local or Portable Drive</span>
          <span class="fp-badge">Recommended</span>
        </div>
        <p class="fp-provider-desc">
          Store photo backups directly on an attached USB/SSD drive or internal disk on this machine.
        </p>
      </button>

      <button
        type="button"
        class="fp-provider-card"
        :class="{ active: mode === 's3' }"
        @click="emit('update:mode', 's3')"
      >
        <div class="fp-provider-head">
          <PhotoIcon name="cloud" :size="22" />
          <span class="fp-provider-title">Amazon S3 / S3-Compatible</span>
        </div>
        <p class="fp-provider-desc">
          Back up your media to AWS S3, MinIO, Wasabi, Backblaze B2, or another S3 bucket.
        </p>
      </button>

      <div class="fp-provider-card disabled" aria-disabled="true">
        <div class="fp-provider-head">
          <PhotoIcon name="cloud" :size="22" />
          <span class="fp-provider-title">Google Cloud Storage / Cloud Drives</span>
          <span class="fp-badge muted">Coming soon</span>
        </div>
        <p class="fp-provider-desc">
          Direct GCS &amp; third-party drive connectors arrive in a future release.
        </p>
      </div>
    </div>

    <div v-if="mode === 'local'" class="fp-local-panel">
      <div class="fp-section-head">
        <span>Detected drives on this system</span>
        <button type="button" class="gp-link-btn" :disabled="drivesLoading" @click="loadDrives">
          <PhotoIcon name="refresh" :size="16" />
          {{ drivesLoading ? 'Scanning…' : 'Refresh drives' }}
        </button>
      </div>

      <p v-if="drivesError" class="gp-error">{{ drivesError }}</p>

      <div v-if="drives.length > 0" class="fp-drive-list">
        <button
          v-for="d in drives"
          :key="d.path"
          type="button"
          class="fp-drive-item"
          :class="{ selected: localRoot === d.suggestedPath || localRoot.startsWith(d.path + '/') }"
          @click="selectDrive(d)"
        >
          <PhotoIcon :name="d.kind === 'folder' ? 'folder' : 'hard_drive'" :size="20" />
          <div class="fp-drive-meta">
            <div class="fp-drive-name">
              <strong>{{ d.name }}</strong>
              <span class="fp-tag">{{ kindLabel(d.kind) }}</span>
              <span v-if="d.hasExistingData" class="fp-tag ok">Existing library</span>
              <span v-if="!d.writable" class="fp-tag warn">Read-only root</span>
            </div>
            <div class="fp-drive-sub">
              <span>{{ d.path }}</span>
              <span v-if="d.totalBytes > 0">
                · {{ formatBytes(d.freeBytes) }} free of {{ formatBytes(d.totalBytes) }}
              </span>
            </div>
          </div>
        </button>
      </div>

      <div class="gp-field" style="margin-top: 14px">
        <label for="local-root-input">Backup storage folder</label>
        <div class="fp-inline-input">
          <input
            id="local-root-input"
            :value="localRoot"
            placeholder="/Volumes/MyDrive/FusionPhotos"
            @input="emit('update:localRoot', ($event.target as HTMLInputElement).value)"
          />
          <button
            type="button"
            class="gp-btn tonal"
            @click="openBrowser(localRoot || drives[0]?.path || '')"
          >
            Browse
          </button>
        </div>
      </div>

      <div v-if="browserOpen && browsing" class="fp-browser">
        <div class="fp-browser-bar">
          <button
            v-if="browsing.parent"
            type="button"
            class="gp-link-btn"
            @click="openBrowser(browsing.parent)"
          >
            ← Up
          </button>
          <code class="fp-path-pill">{{ browsing.path }}</code>
          <button type="button" class="gp-link-btn" @click="useCurrentBrowseFolder">
            Use FusionPhotos here
          </button>
        </div>
        <div class="fp-browser-dirs">
          <button
            v-for="sub in browsing.dirs"
            :key="sub.path"
            type="button"
            class="fp-dir-chip"
            @click="selectSubdir(sub.path)"
          >
            <PhotoIcon name="folder" :size="15" />
            <span>{{ sub.name }}</span>
          </button>
          <span v-if="browsing.dirs.length === 0" class="fp-muted">No subfolders</span>
        </div>
        <div class="fp-mkdir-row">
          <input
            v-model="newFolderName"
            placeholder="New folder name (e.g. FusionPhotos)"
            @keydown.enter.prevent="createFolder"
          />
          <button
            type="button"
            class="gp-btn tonal"
            :disabled="creatingFolder || !newFolderName.trim()"
            @click="createFolder"
          >
            <PhotoIcon name="folder_plus" :size="16" />
            Create folder
          </button>
        </div>
        <p v-if="browseError" class="gp-error">{{ browseError }}</p>
      </div>
    </div>

    <div v-else class="fp-s3-panel">
      <div class="fp-two-col">
        <div class="gp-field">
          <label for="s3-endpoint">S3 Endpoint</label>
          <input
            id="s3-endpoint"
            v-model="s3Form.endpoint"
            placeholder="s3.us-east-1.amazonaws.com or localhost:9000"
          />
        </div>
        <div class="gp-field">
          <label for="s3-bucket">Bucket name</label>
          <input id="s3-bucket" v-model="s3Form.bucket" placeholder="fusion-photos-media" />
        </div>
      </div>

      <div class="fp-two-col">
        <div class="gp-field">
          <label for="s3-region">Region</label>
          <input id="s3-region" v-model="s3Form.region" placeholder="us-east-1" />
        </div>
        <div class="gp-field">
          <label for="s3-pub">Public endpoint (optional)</label>
          <input
            id="s3-pub"
            v-model="s3Form.publicEndpoint"
            placeholder="Same as endpoint if blank"
          />
        </div>
      </div>

      <div class="fp-two-col">
        <div class="gp-field">
          <label for="s3-ak">Access Key ID</label>
          <input
            id="s3-ak"
            v-model="s3Form.accessKey"
            :placeholder="allowKeepS3Secrets ? '(keep existing key)' : 'AKIA…'"
          />
        </div>
        <div class="gp-field">
          <label for="s3-sk">Secret Access Key</label>
          <input
            id="s3-sk"
            v-model="s3Form.secretKey"
            type="password"
            :placeholder="allowKeepS3Secrets ? '(keep existing secret)' : ''"
          />
        </div>
      </div>

      <label class="gp-check" style="margin-top: 8px">
        <input v-model="s3Form.useSsl" type="checkbox" />
        Use HTTPS / TLS when connecting to this S3 endpoint
      </label>
    </div>

    <div class="fp-test-row">
      <button type="button" class="gp-btn tonal" :disabled="testing" @click="testConnection">
        {{ testing ? 'Testing…' : 'Test storage connection' }}
      </button>
      <span v-if="testResult && testResult.available" class="fp-test-ok">
        <PhotoIcon name="check" :size="16" />
        Ready ({{ testResult.location }}
        <template v-if="testResult.freeBytes"> · {{ formatBytes(testResult.freeBytes) }} free</template>)
      </span>
      <span v-else-if="testError" class="gp-error" style="margin: 0">{{ testError }}</span>
    </div>
  </div>
</template>
