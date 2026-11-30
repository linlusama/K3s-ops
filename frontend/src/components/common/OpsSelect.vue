<script setup lang="ts">
import { computed, nextTick, onUnmounted, ref, useId, watch } from 'vue'
import OpsIcon from './OpsIcon.vue'

export interface SelectOption { value: string; label: string; description?: string; icon?: string; disabled?: boolean }
const props = withDefaults(defineProps<{ modelValue?: string; options: SelectOption[]; label: string; disabled?: boolean; placeholder?: string; searchable?: boolean; iconOnly?: boolean }>(), { placeholder: '请选择' })
const emit = defineEmits<{ 'update:modelValue': [value: string]; change: [value: string] }>()
const id = useId()
const open = ref(false)
const root = ref<HTMLElement>()
const trigger = ref<HTMLButtonElement>()
const menu = ref<HTMLElement>()
const searchInput=ref<HTMLInputElement>(),searchQuery=ref('')
const visibleOptions=computed(()=>props.options.filter(o=>!props.searchable||[o.label,o.description,o.value].join(' ').toLowerCase().includes(searchQuery.value.trim().toLowerCase())))
const active = ref(0)
const placement = ref<Record<string, string>>({})
let anchorTop=0,anchorLeft=0
const selected = computed(() => props.options.find(o => o.value === props.modelValue))

async function show() {
  if (props.disabled || !props.options.length) return
  searchQuery.value=''
  const r = trigger.value!.getBoundingClientRect()
  anchorTop=r.top;anchorLeft=r.left
  const below = window.innerHeight - r.bottom - 12
  const above = r.top - 12
  const up = below < 220 && above > below
  const width = Math.min(Math.max(r.width, 240), window.innerWidth - 24)
  placement.value = { left: `${Math.max(12, Math.min(r.left, window.innerWidth - width - 12))}px`, width: `${width}px`, maxHeight: `${Math.max(100, Math.min(320, up ? above : below))}px`, ...(up ? { bottom: `${window.innerHeight - r.top + 6}px` } : { top: `${r.bottom + 6}px` }) }
  active.value = enabledIndex(Math.max(0, props.options.findIndex(o => o.value === props.modelValue)))
  open.value = true
  await nextTick()
  if(props.searchable)searchInput.value?.focus();else focusOption()
}
function enabledIndex(start:number,direction=1){const options=visibleOptions.value;for(let i=0;i<options.length;i++){const index=(start+direction*i+options.length)%options.length;if(!options[index]?.disabled)return index}return -1}
function searchKey(e:KeyboardEvent){
 if(e.key==='Enter'){e.preventDefault();const index=enabledIndex(0),option=visibleOptions.value[index];if(option)choose(option.value)}
 else if(e.key==='ArrowDown'||e.key==='ArrowUp'){e.preventDefault();active.value=e.key==='ArrowDown'?enabledIndex(0):enabledIndex(visibleOptions.value.length-1,-1);focusOption()}
 else if(e.key==='Escape'){e.preventDefault();close(true)}else if(e.key==='Tab')close()
}
watch(searchQuery,()=>active.value=0)
function focusOption() {
  const container=menu.value,option=container?.querySelectorAll<HTMLButtonElement>('[role="option"]')[active.value]
  if(!container||!option)return
  option.focus({preventScroll:true})
  // Scroll the option list only. scrollIntoView can also scroll its enclosing
  // drawer, which would immediately close a newly opened menu.
  const searchHeight=container.querySelector<HTMLElement>('.select-search')?.offsetHeight||0
  if(option.offsetTop<container.scrollTop+searchHeight)container.scrollTop=Math.max(0,option.offsetTop-searchHeight)
  else if(option.offsetTop+option.offsetHeight>container.scrollTop+container.clientHeight)container.scrollTop=option.offsetTop+option.offsetHeight-container.clientHeight
}
function close(focus = false) { open.value = false; if (focus) trigger.value?.focus({ preventScroll: true }) }
function choose(value: string) { emit('update:modelValue', value); emit('change', value); close(true) }
function key(e: KeyboardEvent) {
  if (e.key === 'Escape' && open.value) { e.preventDefault(); e.stopPropagation(); close(true); return }
  if (e.key === 'Tab') { close(); return }
  if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(e.key)) return
  e.preventDefault()
  if (!open.value) { void show(); return }
  const n = visibleOptions.value.length
  if (!n) return
  active.value = e.key === 'Home' ? enabledIndex(0) : e.key === 'End' ? enabledIndex(n-1,-1) : enabledIndex((active.value+(e.key==='ArrowDown'?1:-1)+n)%n,e.key==='ArrowDown'?1:-1)
  focusOption()
}
function outside(e: Event) { if (!root.value?.contains(e.target as Node)) close() }
function scroll(e: Event) {
  if(menu.value?.contains(e.target as Node))return
  const r=trigger.value?.getBoundingClientRect()
  // Ignore a queued scroll event from bringing the trigger into view before
  // the click. Close only if the anchor actually moved after opening.
  if(!r||Math.abs(r.top-anchorTop)>.5||Math.abs(r.left-anchorLeft)>.5)close()
}
function cleanup() { document.removeEventListener('pointerdown', outside); window.removeEventListener('resize', outside); document.removeEventListener('scroll', scroll, true) }
watch(open, v => { cleanup(); if (v) { document.addEventListener('pointerdown', outside); window.addEventListener('resize', outside); document.addEventListener('scroll', scroll, true) } })
watch(() => props.disabled, v => { if (v) close() })
onUnmounted(cleanup)
</script>

<template>
  <div ref="root" class="ops-select" :class="{ 'icon-select': iconOnly }" @keydown="key">
    <button ref="trigger" type="button" class="select-trigger" role="combobox" :aria-label="label"
      :title="iconOnly ? label + ' · ' + (selected?.label ?? placeholder) : undefined"
      :aria-description="iconOnly ? selected?.label : undefined" :aria-expanded="open" :aria-controls="id"
      aria-haspopup="listbox" :disabled="disabled || !options.length" @click="open ? close(true) : show()">
      <OpsIcon v-if="iconOnly && selected?.icon" :name="selected.icon" :size="16" />
      <span v-else>{{ selected?.label ?? placeholder }}</span>
      <OpsIcon name="chevron" :size="iconOnly ? 12 : 15" :class="{ rotated: open }" />
    </button>
    <Transition name="select-pop"><div v-if="open" :id="id" ref="menu" class="select-menu" role="listbox" :aria-label="label" :style="placement">
      <label v-if="searchable" class="select-search"><OpsIcon name="search" :size="13"/><input ref="searchInput" v-model="searchQuery" :aria-label="'搜索'+label" placeholder="输入名称筛选" @keydown.stop="searchKey"/></label>
      <button v-for="(o, i) in visibleOptions" :key="o.value" type="button" role="option" :aria-selected="o.value === modelValue" :disabled="o.disabled" :tabindex="i === active ? 0 : -1" @click="choose(o.value)">
        <span class="select-option-label">
          <OpsIcon v-if="o.icon" :name="o.icon" :size="16" />
          <span><strong>{{ o.label }}</strong><small v-if="o.description">{{ o.description }}</small></span>
        </span>
        <OpsIcon v-if="o.value === modelValue" name="check" :size="16" />
      </button>
      <div v-if="!visibleOptions.length" class="select-no-results" role="status">没有匹配选项</div>
    </div></Transition>
  </div>
</template>

<style scoped>
.select-search{display:flex;align-items:center;gap:7px;padding:8px;position:sticky;top:0;z-index:1;background:var(--surface-raised);border-bottom:1px solid var(--border);color:var(--text-2);margin-bottom:4px}.select-search input{color:var(--text-1);font:inherit;font-size:12px;border:0;outline:0;width:100%;min-width:0;padding:4px;background:none}.select-no-results{padding:16px 10px;font-size:12px;color:var(--text-2)}
.ops-select{display:inline-flex;min-width:140px;max-width:100%;position:relative}
.icon-select{flex-shrink:0;min-width:0}.icon-select .select-trigger{gap:5px;padding-inline:9px}
.select-option-label{display:flex;align-items:center;gap:9px;min-width:0}
.select-trigger{display:flex;align-items:center;justify-content:space-between;gap:16px;width:100%;min-height:40px;padding:9px 12px;border:1px solid var(--control-border);background:var(--panel);border-radius:9px;color:var(--text-1);font:inherit;font-size:13px;cursor:pointer;box-shadow:var(--shadow)}
.select-trigger>span{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.select-trigger:hover:not(:disabled){border-color:var(--control-hover)}.select-trigger:disabled{opacity:.55;cursor:not-allowed}.rotated{transform:rotate(180deg)}svg{transition:transform .2s}
.select-menu{position:fixed;z-index:250;overflow-y:auto;overscroll-behavior:contain;padding:5px;background:var(--surface-raised);border:1px solid var(--border);border-radius:12px;box-shadow:var(--floating-shadow)}
.select-menu button{display:flex;align-items:center;justify-content:space-between;gap:15px;width:100%;border:0;border-radius:7px;background:transparent;padding:10px 11px;text-align:left;color:var(--text-1);font:inherit;font-size:13px;cursor:pointer}.select-menu button:hover,.select-menu button:focus-visible{background:var(--surface-inset);outline:0}.select-menu button[aria-selected="true"]{background:var(--surface-selected)}.select-menu strong{font-weight:500}.select-menu small{display:block;color:var(--text-2);margin-top:2px}.select-menu button:disabled{opacity:.4}
.select-pop-enter-active,.select-pop-leave-active{transition:opacity 120ms,transform 120ms}.select-pop-enter-from,.select-pop-leave-to{opacity:0;transform:translateY(-4px)}
</style>
