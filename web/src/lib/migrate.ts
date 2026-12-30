/**
 * Converts legacy E2EE assets (keyEnvelope !== '') into standard readable files under
 * Photos/YYYY/YYYY-MM/ using the user's unlocked vault key.
 */
import { API } from './api'
import { sha256Hex } from './crypto'
import type { LocalAsset } from './db'
import { decryptManifest, fetchAndDecrypt } from './resources'

export interface MigrationProgress {
  total: number
  done: number
  converted: number
  failed: number
  currentFile: string
  errors: string[]
}

export async function convertLegacyEncryptedAssets(opts: {
  assets: LocalAsset[]
  vaultKey: Uint8Array
  onProgress?: (p: MigrationProgress) => void
}): Promise<MigrationProgress> {
  const targets = opts.assets.filter((a) => Boolean(a.keyEnvelope) && !a.deleted)
  const state: MigrationProgress = {
    total: targets.length,
    done: 0,
    converted: 0,
    failed: 0,
    currentFile: '',
    errors: [],
  }
  if (targets.length === 0) {
    opts.onProgress?.({ ...state })
    return state
  }

  let cursor = 0
  const concurrency = Math.min(3, targets.length)

  async function worker() {
    while (true) {
      const idx = cursor++
      if (idx >= targets.length) return
      const asset = targets[idx]
      try {
        const manifest = await decryptManifest(asset, opts.vaultKey)
        state.currentFile = manifest.fileName || asset.assetId
        opts.onProgress?.({ ...state })

        const origBytes = await fetchAndDecrypt(asset.assetId, 'original', opts.vaultKey)
        const actualSha = await sha256Hex(origBytes)
        if (manifest.originalSha256 && actualSha.toLowerCase() !== manifest.originalSha256.toLowerCase()) {
          throw new Error(`Checksum mismatch on ${manifest.fileName || asset.assetId}`)
        }

        const cleanManifest = {
          ...manifest,
          originalSha256: actualSha,
          originalSize: origBytes.byteLength,
          mode: 'plaintext',
          crypto: { payload: 'none', v: 1 },
        }

        const form = new FormData()
        form.append('manifest', JSON.stringify(cleanManifest))
        form.append(
          'original',
          new Blob([origBytes.buffer.slice(origBytes.byteOffset, origBytes.byteOffset + origBytes.byteLength) as ArrayBuffer], {
            type: manifest.mimeType || 'application/octet-stream',
          }),
          manifest.fileName || `${asset.assetId}.bin`,
        )

        for (const variant of ['preview', 'thumbnail', 'original_motion'] as const) {
          if (!asset.resources[variant]) continue
          try {
            const varBytes = await fetchAndDecrypt(asset.assetId, variant, opts.vaultKey)
            const varMime = variant === 'original_motion' ? 'video/quicktime' : 'image/jpeg'
            form.append(
              variant,
              new Blob([varBytes.buffer.slice(varBytes.byteOffset, varBytes.byteOffset + varBytes.byteLength) as ArrayBuffer], {
                type: varMime,
              }),
              variant,
            )
          } catch {
            /* missing optional derivative should not block migrating the original */
          }
        }

        await API.decryptMigrateAsset(asset.assetId, form)
        state.converted += 1
      } catch (e) {
        state.failed += 1
        const msg = e instanceof Error ? e.message : String(e)
        if (state.errors.length < 10) {
          state.errors.push(`${asset.fileName || asset.assetId}: ${msg}`)
        }
      } finally {
        state.done += 1
        opts.onProgress?.({ ...state, errors: [...state.errors] })
      }
    }
  }

  await Promise.all(Array.from({ length: concurrency }, () => worker()))
  return state
}
