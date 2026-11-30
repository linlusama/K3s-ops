<script setup lang="ts">
withDefaults(defineProps<{ name: string; size?: number }>(), { size: 18 })
const paths: Record<string, string> = {
  plus: 'M12 5v14 M5 12h14',
  star: 'm12 3 2.8 5.7 6.3.9-4.5 4.4 1.1 6.2L12 17.3l-5.7 2.9 1.1-6.2-4.5-4.4 6.3-.9L12 3z',
  edit: 'm16 3 5 5-12 12-6 1 1-6L16 3z M13 6l5 5',
  trash: 'M3 6h18 M9 6V3h6v3 M5 6l1 15h12l1-15 M10 10v7 M14 10v7',
  overview: 'M3 3h18v18H3z M3 9h18 M9 9v12',
  layers: 'm12 3 9 5-9 5-9-5 9-5z M3 12l9 5 9-5 M3 16l9 5 9-5',
  branch: 'M6 3v12a3 3 0 1 0 3 3 M6 6h8a4 4 0 0 1 4 4v5 M3 3a3 3 0 1 0 6 0 M15 18a3 3 0 1 0 6 0 3 3 0 1 0-6 0',
  server: 'M3 3h18v7H3z M3 14h18v7H3z M6 6h.01 M6 17h.01',
  grid: 'M3 3h7v7H3z M14 3h7v7h-7z M3 14h7v7H3z M14 14h7v7h-7z',
  box: 'm12 3 9 5v8l-9 5-9-5V8l9-5z M3 8l9 5 9-5 M12 13v8 M7.5 5.5l9 5',
  network: 'M9 3h6v6H9z M3 15h6v6H3z M15 15h6v6h-6z M12 9v3 M6 15v-3h12v3',
  database: 'M3 6c0-4 18-4 18 0s-18 4-18 0 M3 6v12c0 4 18 4 18 0V6 M3 12c0 4 18 4 18 0',
  settings: 'M4 5h16 M4 12h16 M4 19h16 M8 2v6 M16 9v6 M8 16v6',
  activity: 'M2 12h5l3-9 4 18 3-9h5',
  shield: 'm12 2 8 4v6c0 5-8 10-8 10S4 17 4 12V6l8-4z M8 12l3 3 5-6',
  filter: 'M3 5h18l-7 8v6l-4 2v-8L3 5z',
  search: 'M16 16l5 5 M18 10a8 8 0 1 0-16 0 8 8 0 1 0 16 0',
  chevron: 'm6 9 6 6 6-6',
  right: 'm9 5 7 7-7 7',
  left: 'm15 5-7 7 7 7',
  arrow: 'M4 12h16 M14 6l6 6-6 6',
  external: 'M14 3h7v7 M21 3 10 14 M10 3H4v17h17v-6',
  check: 'm5 12 4 4L19 6',
  alert: 'M12 8v5 M12 17h.01 M10 3 2 19h20L14 3z',
  circle: 'M22 12a10 10 0 1 0-20 0 10 10 0 1 0 20 0 M12 8v5 M12 17h.01',
  loader: 'M21 12a9 9 0 1 1-9-9',
  close: 'm6 6 12 12 M18 6 6 18',
  menu: 'M4 6h16 M4 12h16 M4 18h16',
  clock: 'M22 12a10 10 0 1 0-20 0 10 10 0 1 0 20 0 M12 6v6l4 2',
  refresh: 'M20 7V2 M20 7h-5 M4 17v5 M4 17h5 M20 7A9 9 0 0 0 4 6 M4 17a9 9 0 0 0 16 1',
  play: 'm7 3 14 9-14 9V3z',
  pause: 'M8 4v16 M16 4v16',
  list: 'M8 6h13 M8 12h13 M8 18h13 M3 6h.01 M3 12h.01 M3 18h.01',
  globe: 'M22 12a10 10 0 1 0-20 0 10 10 0 1 0 20 0 M2 12h20 M12 2c6 6 6 14 0 20-6-6-6-14 0-20',
  terminal: 'm4 5 6 7-6 7 M13 19h7',
  logout: 'M9 3H3v18h6 M9 12h12 M16 7l5 5-5 5',
  copy: 'M8 8h13v13H8z M16 8V3H3v13h5',
  download: 'M12 3v12 M7 10l5 5 5-5 M4 16v5h16v-5',
  maximize: 'M8 3H3v5 M16 3h5v5 M21 16v5h-5 M8 21H3v-5',
  minimize: 'M3 8h5V3 M21 8h-5V3 M16 21v-5h5 M8 21v-5H3',
  monitor: 'M3 4h18v13H3z M12 17v4 M8 21h8',
  sun: 'M16 12a4 4 0 1 1-8 0 4 4 0 1 1 8 0z M12 2v2 M12 20v2 M2 12h2 M20 12h2 M4.93 4.93l1.42 1.42 M17.65 17.65l1.42 1.42 M19.07 4.93l-1.42 1.42 M6.35 17.65l-1.42 1.42',
  moon: 'M20.9 13.4A9 9 0 1 1 10.6 3.1 7 7 0 0 0 20.9 13.4z',
}
</script>

<template>
  <svg :width="size" :height="size" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" class="ops-icon"><path :d="paths[name] || paths.box" /></svg>
</template>

<style scoped>.ops-icon { flex-shrink: 0; vertical-align: middle; }</style>
