import { defineStore } from 'pinia'
import { ref } from 'vue'
import { getProfileBridge } from '@/services/profiles'
import type { AppProfile, ResolvedProfile } from '@/types/dictation'

export const useProfileStore = defineStore('profiles', () => {
  const profiles = ref<AppProfile[]>([])
  const activeResolved = ref<ResolvedProfile | null>(null)
  const loading = ref(false)
  const saving = ref(false)
  const error = ref('')

  async function loadProfiles() {
    loading.value = true
    error.value = ''
    try {
      profiles.value = await getProfileBridge().listProfiles()
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err)
    } finally {
      loading.value = false
    }
  }

  async function upsertProfile(profile: AppProfile) {
    saving.value = true
    error.value = ''
    try {
      await getProfileBridge().upsertProfile(profile)
      profiles.value = await getProfileBridge().listProfiles()
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err)
      throw err
    } finally {
      saving.value = false
    }
  }

  async function deleteProfile(id: string) {
    error.value = ''
    try {
      await getProfileBridge().deleteProfile(id)
      profiles.value = profiles.value.filter((p) => p.id !== id)
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err)
    }
  }

  async function toggleProfile(id: string, enabled: boolean) {
    error.value = ''
    try {
      const updated = await getProfileBridge().toggleProfile(id, enabled)
      profiles.value = profiles.value.map((p) => (p.id === id ? updated : p))
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err)
    }
  }

  async function probeActiveTarget() {
    try {
      activeResolved.value = await getProfileBridge().resolveActiveTarget()
    } catch {
      activeResolved.value = null
    }
  }

  return {
    profiles,
    activeResolved,
    loading,
    saving,
    error,
    loadProfiles,
    upsertProfile,
    deleteProfile,
    toggleProfile,
    probeActiveTarget
  }
})
