<script setup lang="ts">
import { ref, computed, watch, nextTick, onUnmounted } from 'vue'
import { useRoute } from 'vue-router'
import { useAuthStore } from '../../stores/auth'
import OpsIcon from '../common/OpsIcon.vue'
import {visibleNavigation,navigationActive} from '../../utils/workspaceUX'
const props = defineProps<{ mobileOpen: boolean; returnFocus?: HTMLElement | null }>()
const emit = defineEmits<{ close: []; navigate: []; fallbackFocus: [] }>()
const collapsed = ref(false)
const route = useRoute()
const auth = useAuthStore()
const expanded=ref<Record<string,boolean>>({})
const groups=computed(()=>visibleNavigation(auth.permissions))
function groupOpen(group:{id:string;collapsible:boolean;items:{path:string}[]}){return !group.collapsible||(expanded.value[group.id]??group.items.some(i=>navigationActive(i.path,route.path,route.query.tab)))}
function toggleGroup(group:{id:string;collapsible:boolean;items:{path:string}[]}){expanded.value[group.id]=!groupOpen(group)}
watch(()=>route.fullPath,()=>{if(props.mobileOpen)navigating=true;for(const group of groups.value)if(group.items.some(item=>navigationActive(item.path,route.path,route.query.tab)))expanded.value[group.id]=true},{flush:'sync'})

const asideRef = ref<HTMLElement>()
const closeBtnRef = ref<HTMLButtonElement>()
const mobileMedia = typeof window !== 'undefined' && typeof window.matchMedia === 'function' ? window.matchMedia('(max-width: 700px)') : null
let returnTo: HTMLElement | null = null
let navigating = false

function isMobileDrawer() {
  return mobileMedia ? mobileMedia.matches : false
}
function drawerFocusables() {
  return [...(asideRef.value?.querySelectorAll<HTMLElement>('button:not(:disabled),a[href],input:not(:disabled),[tabindex="0"]') || [])]
    .filter((el) => el.getClientRects().length > 0 && !el.closest('[inert]'))
}
function dismiss() {
  navigating = false
  emit('close')
}
function navigate() {
  navigating = true
  emit('navigate')
  emit('close')
}
function onDrawerKey(e: KeyboardEvent) {
  if (!props.mobileOpen || !isMobileDrawer()) return
  if (e.key === 'Escape') {
    e.preventDefault()
    dismiss()
    return
  }
  if (e.key === 'Tab') {
    const els = drawerFocusables(), first = els[0], last = els.at(-1)
    if (!first) { e.preventDefault(); asideRef.value?.focus(); return }
    if (e.shiftKey && (document.activeElement === first || !els.includes(document.activeElement as HTMLElement))) {
      e.preventDefault(); last?.focus()
    } else if (!e.shiftKey && (document.activeElement === last || !els.includes(document.activeElement as HTMLElement))) {
      e.preventDefault(); first.focus()
    }
  }
}
watch(() => props.mobileOpen, async (open, prev) => {
  if (typeof window === 'undefined') return
  window.removeEventListener('keydown', onDrawerKey)
  if (open && isMobileDrawer()) {
    returnTo = props.returnFocus || (document.activeElement as HTMLElement | null)
    navigating = false
    window.addEventListener('keydown', onDrawerKey)
    await nextTick()
    if (!props.mobileOpen || !isMobileDrawer()) return
    if (closeBtnRef.value && closeBtnRef.value.getClientRects().length > 0) closeBtnRef.value.focus({ preventScroll: true })
    else asideRef.value?.focus({ preventScroll: true })
  } else if (prev && !open) {
    const target = returnTo || props.returnFocus
    const shouldRestore = !navigating
    returnTo = null
    navigating = false
    await nextTick()
    if (!shouldRestore || props.mobileOpen) return
    if (target?.isConnected && !target.closest('[inert]')) {
      target.focus({ preventScroll: true })
      if (document.activeElement === target) return
    }
    emit('fallbackFocus')
  }
})
onUnmounted(() => {
  if (typeof window !== 'undefined') window.removeEventListener('keydown', onDrawerKey)
})
</script>
<template>
  <button v-if="mobileOpen" type="button" class="nav-scrim" aria-label="关闭导航" @click="dismiss"></button>
  <aside id="side-navigation" ref="asideRef" class="sidenav" :class="{ collapsed, 'mobile-open': mobileOpen }" :role="mobileOpen ? 'dialog' : undefined" :aria-modal="mobileOpen ? 'true' : undefined" tabindex="-1" aria-label="工作空间导航">
    <div class="brand"><router-link :to="auth.landing()" @click="navigate"><span class="logo">K3</span><span class="brand-name">K3s Ops</span></router-link><button type="button" class="collapse" :aria-label="collapsed ? '展开导航' : '收起导航'" @click="collapsed = !collapsed"><OpsIcon name="menu" :size="16" /></button><button ref="closeBtnRef" type="button" class="btn icon-btn nav-close" aria-label="关闭导航" @click="dismiss"><OpsIcon name="close" :size="16" /></button></div>
    <nav aria-label="主导航"><section v-for="group in groups" :key="group.label"><button v-if="group.collapsible&&!collapsed" class="nav-group-toggle" :aria-expanded="groupOpen(group)" :aria-controls="'nav-group-'+group.id" @click="toggleGroup(group)">{{group.label}}<OpsIcon name="chevron" :size="13" :class="{turned:groupOpen(group)}"/></button><div v-else class="nav-caption">{{ group.label }}</div><div :id="'nav-group-'+group.id" v-show="groupOpen(group)||collapsed"><router-link v-for="it in group.items" :key="it.path" :to="it.path" class="nav-item" :class="{ active: navigationActive(it.path,route.path,route.query.tab) }" :aria-current="navigationActive(it.path,route.path,route.query.tab) ? 'page' : undefined" :title="it.label" @click="navigate"><OpsIcon :name="it.icon" :size="18" /><span class="label">{{ it.label }}</span></router-link></div></section></nav>
    <router-link to="/mcp" class="foot" title="个人 MCP 接入" @click="navigate"><span class="avatar">{{ (auth.username || '?').slice(0,1).toUpperCase() }}</span><div class="identity"><strong>{{ auth.username || '加载身份…' }}</strong><small>{{ auth.roleName }}</small></div><span v-if="!collapsed" class="mcp-link">MCP</span></router-link>
  </aside>
</template>
<style scoped>
.nav-group-toggle{display:flex;align-items:center;justify-content:space-between;width:100%;border:0;background:none;color:var(--text-3);font:inherit;font-size:11px;padding:7px 13px 10px;cursor:pointer;text-align:left}.nav-group-toggle:hover{color:var(--text-1)}.nav-group-toggle svg{transition:transform 150ms;transform:rotate(-90deg)}.nav-group-toggle .turned{transform:rotate(0)}.nav-close{display:none}

.sidenav{width:var(--sidebar-w);background:var(--side);border-right:1px solid var(--border);display:flex;flex-direction:column;flex-shrink:0;transition:width 220ms var(--ease);min-height:0;outline:0}.brand{display:flex;align-items:center;justify-content:space-between;padding:25px 16px 23px;gap:5px}.brand>a{display:flex;align-items:center;gap:10px;text-decoration:none;white-space:nowrap}.logo{width:32px;height:32px;display:grid;place-items:center;background:var(--primary);color:var(--on-primary);font-size:12px;font-weight:700;border-radius:10px;box-shadow:var(--shadow)}.brand-name{font-size:17px;letter-spacing:-.5px;font-weight:650}.collapse{border:0;background:transparent;color:var(--text-2);padding:5px;border-radius:6px}.collapse:hover{background:var(--surface-hover)}nav{padding:0 12px 16px;flex:1;overflow-y:auto;min-height:0}section+section{margin-top:20px}.nav-caption{color:var(--text-3);font-size:11px;padding:5px 13px 9px;white-space:nowrap}.nav-item{display:flex;align-items:center;gap:11px;padding:11px 13px;min-height:43px;border-radius:10px;color:var(--text-2);text-decoration:none;font-size:13px;margin-bottom:3px;white-space:nowrap;border:1px solid transparent;transition:background 150ms,color 150ms,box-shadow 150ms}.nav-item:hover{background:var(--surface-inset);color:var(--text-1)}.nav-item.active{background:var(--panel);color:var(--text-1);font-weight:600;border-color:var(--border);box-shadow:var(--shadow)}.mcp-link{font-size:10px;margin-left:auto;color:var(--text-2)}.foot{text-decoration:none;color:inherit;padding:16px 10px;margin:0 16px;border-top:1px solid var(--border);display:flex;align-items:center;gap:10px}.avatar{display:grid;place-items:center;width:29px;height:29px;border-radius:50%;background:var(--surface-hover);color:var(--text-2);font-size:12px;flex-shrink:0}.identity{display:flex;flex-direction:column;min-width:0}.identity strong{font-size:12px;overflow:hidden;text-overflow:ellipsis}.identity small{color:var(--text-2);font-size:11px}.collapsed{width:72px}.collapsed .brand{padding:20px 18px;flex-direction:column;gap:10px}.collapsed .brand-name,.collapsed .label,.collapsed .nav-caption,.collapsed .identity{display:none}.collapsed .nav-item{justify-content:center;padding:12px 8px}.collapsed .foot{margin:0 10px}.nav-scrim{display:none}
@media(max-width:700px){.sidenav,.sidenav.collapsed{position:fixed;inset:0 auto 0 0;width:224px;z-index:90;transform:translateX(-100%);transition:transform 220ms var(--ease);box-shadow:var(--floating-shadow)}.sidenav:not(.mobile-open){visibility:hidden}.sidenav.mobile-open{transform:translateX(0);visibility:visible}.nav-scrim{display:block;position:fixed;inset:0;z-index:89;background:var(--scrim);backdrop-filter:blur(3px);border:0}.collapse{display:none}.nav-close{display:inline-flex}.collapsed .brand{padding:25px 16px;flex-direction:row}.collapsed .brand-name,.collapsed .label,.collapsed .nav-caption,.collapsed .identity{display:block}.collapsed .nav-item{justify-content:flex-start;padding:11px 13px}}
</style>
