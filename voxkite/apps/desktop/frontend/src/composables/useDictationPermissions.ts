import { computed, onMounted, onUnmounted } from 'vue'
import { useDictationStore } from '@/stores/dictation'
import { usePreferenceStore } from '@/stores/preferences'
import type { PermissionStatus } from '@/types/preferences'

export function needsPermission(status?: PermissionStatus): boolean {
  return !!status && !status.granted && ['denied', 'restricted', 'not_determined'].includes(status.state)
}

// Dictation config and Settings both carry a dated snapshot. Returning from System
// Settings must not restore the older one or discard an unsaved shortcut edit.
export function useDictationPermissions() {
  const dictation = useDictationStore()
  const prefs = usePreferenceStore()
  const refresh = () => { if (!prefs.permissionsLoading) void prefs.refreshPermissions() }
  onMounted(() => window.addEventListener('focus', refresh))
  onUnmounted(() => window.removeEventListener('focus', refresh))
  return computed(() => {
    const saved = dictation.permissions
    const current = prefs.permissions
    if (!current || !saved) return current ?? saved
    return Date.parse(current.checkedAt) >= Date.parse(saved.checkedAt) ? current : saved
  })
}
