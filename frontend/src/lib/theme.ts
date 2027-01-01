import { useStyleInjector, useThemeStore } from '@loykin/designkit'

// Violet. Blue, green, amber and red tell the state of a process, so none of
// them is the color of a button as well.
const PRIMARY_HUE = 293

const STORAGE_KEY = 'provisr-theme' // also read by index.html, before the first paint

const { setGlobal } = useThemeStore.getState()
setGlobal({
  primaryHue: PRIMARY_HUE,
  darkMode: document.documentElement.classList.contains('dark'),
})

/** Writes the colors into the page. Used once, by the app. */
export const useTheme = () => useStyleInjector()

export const useDarkMode = () => useThemeStore((s) => s.global.darkMode)

export function setDarkMode(darkMode: boolean) {
  setGlobal({ darkMode })
  try {
    localStorage.setItem(STORAGE_KEY, darkMode ? 'dark' : 'light')
  } catch {
    // Storage may be blocked; the choice then lasts until the page is reloaded.
  }
}
