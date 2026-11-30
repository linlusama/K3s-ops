import { defineStore } from 'pinia'
import { onScopeDispose, ref, watch } from 'vue'

type ThemePreference = 'system' | 'light' | 'dark'
const storageKey = 'k3sops.theme'

function preferenceOf(value: string | null): ThemePreference {
  return value === 'light' || value === 'dark' ? value : 'system'
}

function savedPreference(): ThemePreference {
  try {
    return preferenceOf(localStorage.getItem(storageKey))
  } catch {
    return 'system'
  }
}

export const useThemeStore = defineStore('theme', () => {
  const preference = ref(savedPreference())
  const systemTheme = window.matchMedia('(prefers-color-scheme: dark)')

  function apply() {
    const resolved = systemTheme.matches ? 'dark' : 'light'
    document.documentElement.dataset.theme = preference.value === 'system' ? resolved : preference.value
  }

  function setPreference(value: string) {
    preference.value = preferenceOf(value)
    try {
      localStorage.setItem(storageKey, preference.value)
    } catch {
      // Keep the selection for this tab if storage is unavailable.
    }
  }

  function sync(event: StorageEvent) {
    if (event.key === storageKey || event.key === null) preference.value = savedPreference()
  }

  watch(preference, apply, { immediate: true, flush: 'sync' })
  systemTheme.addEventListener('change', apply)
  window.addEventListener('storage', sync)
  onScopeDispose(() => {
    systemTheme.removeEventListener('change', apply)
    window.removeEventListener('storage', sync)
  })

  return { preference, setPreference }
})
