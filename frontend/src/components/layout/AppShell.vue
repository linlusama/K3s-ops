<script setup lang="ts">
import { computed,nextTick,onUnmounted,provide,ref,watch } from 'vue'
import {logWorkspaceFocusKey} from '../../composables/logWorkspace'
import { useRoute, useRouter } from 'vue-router'
import { usePolling } from '../../composables/usePolling'
import SideNav from './SideNav.vue'
import TopBar from './TopBar.vue'
import ScopeContext from './ScopeContext.vue'
import Toast from '../common/Toast.vue'
import { useBusinessStore } from '../../stores/business'
import { useReleaseStore } from '../../stores/releases'
import { useClusterStore } from '../../stores/cluster'
import { useScopeStore } from '../../stores/scope'
import { useAuthStore } from '../../stores/auth'
import {canAccessPage} from '../../utils/configurationCenter'
const menuOpen = ref(false)
const menuTrigger = ref<HTMLElement | null>(null)
const content = ref<HTMLElement>()
function toggleMenu(event?: Event) {
  const next = !menuOpen.value
  if (next) menuTrigger.value = (event?.currentTarget as HTMLElement | null) || (document.activeElement as HTMLElement | null)
  menuOpen.value = next
}
async function focusContent() {
  await nextTick()
  content.value?.focus({ preventScroll: true })
}
function handleDrawerNavigate() {
  if (!isMobile.value || !menuOpen.value) return
  menuOpen.value = false
  void focusContent()
}
const route = useRoute()
const auth=useAuthStore(),router=useRouter(),cluster=useClusterStore(),releases=useReleaseStore()
const mobileMedia = typeof window !== 'undefined' && typeof window.matchMedia === 'function' ? window.matchMedia('(max-width: 700px)') : null
const isMobile = ref(mobileMedia?.matches ?? false)
function updateMobile() {
  isMobile.value = mobileMedia?.matches ?? false
  if (!isMobile.value) menuOpen.value = false
}
mobileMedia?.addEventListener('change', updateMobile)
onUnmounted(() => mobileMedia?.removeEventListener('change', updateMobile))
const logFocus=ref(false)
provide(logWorkspaceFocusKey,logFocus)
const logPage=computed(()=>route.path==='/observability'&&route.query.tab==='logs'),focused=computed(()=>logPage.value&&logFocus.value)
watch(logPage,()=>{if(!logPage.value)logFocus.value=false})
watch(()=>auth.accessKey,()=>logFocus.value=false)
const retrying=ref(false)
watch(()=>auth.accessKey,()=>{useBusinessStore().reset();useReleaseStore().reset();useClusterStore().reset();useScopeStore().set('');useScopeStore().setBusiness('')},{flush:'sync',immediate:true})
async function reconnect(){retrying.value=true;try{await auth.restore(true);if(route.path!=='/forbidden'&&!canAccessPage(route.path,auth.permissions))await router.replace(auth.landing());await cluster.loadCluster()}catch{/* Keep the current page and show the connection banner. */}finally{retrying.value=false}}
usePolling(reconnect)
watch(() => route.fullPath, async () => {
  const fromDrawer = isMobile.value && menuOpen.value
  // Query-only changes (scope, filters, history) close the drawer and leave the scroll position alone.
  menuOpen.value = false
  if (!fromDrawer) return
  await focusContent()
})
// Only a real page change scrolls the workspace back to the top.
watch(() => route.path, async () => {
  await nextTick()
  content.value?.scrollTo({ top: 0 })
})
</script>
<template>
  <div class="shell">
    <a class="skip-link" href="#workspace-content">跳到页面内容</a>
    <div v-show="!focused" class="shell-navigation"><SideNav :mobile-open="menuOpen" :return-focus="menuTrigger" @close="menuOpen = false" @navigate="handleDrawerNavigate" @fallback-focus="focusContent" /></div>
    <div class="main" :inert="isMobile && menuOpen"><TopBar v-show="!focused" :key="auth.accessKey" :menu-open="menuOpen" @menu="toggleMenu" /><ScopeContext v-show="!focused"/><main id="workspace-content" ref="content" class="content" :class="{'log-content':logPage}" tabindex="-1"><div v-if="auth.restoreError" class="connection-banner" role="status"><div><strong>连接暂时中断，正在保留当前页面</strong><span>{{auth.restoreError}}</span></div><button class="btn" :disabled="retrying" @click="reconnect">{{retrying?'正在重连…':'重试连接'}}</button></div><div v-else-if="cluster.localStale && !focused" class="connection-banner mobile-stale-banner" role="status"><div><strong>连接异常，数据可能已过期</strong><span>最近一次读取集群状态失败，正在保留上次结果。</span></div><div class="banner-actions"><router-link v-if="auth.can('page.operations')" class="btn" to="/operations">任务记录<span v-if="releases.active.length" class="banner-count">{{releases.active.length}}</span></router-link><button class="btn" :disabled="retrying" @click="reconnect">{{retrying?'正在重连…':'重试连接'}}</button></div></div><div v-if="auth.restricted&&!focused" class="scope-banner">当前仅展示角色授权的业务与命名空间资源</div><router-view v-if="auth.username" v-slot="{ Component }"><Transition name="route" mode="out-in"><component :is="Component" :key="route.path+auth.accessKey" /></Transition></router-view></main></div>
  </div><Toast />
</template>
<style scoped>
.connection-banner{display:flex;align-items:center;justify-content:space-between;gap:18px;padding:14px 30px;border-bottom:1px solid var(--border);background:var(--panel)}.connection-banner>div:first-child{display:grid;gap:5px;min-width:0}.connection-banner strong{font-size:13px;font-weight:550}.connection-banner span{font-size:12px;color:var(--text-2);overflow-wrap:anywhere}.connection-banner .btn{flex-shrink:0}.mobile-stale-banner{display:none}.banner-actions{display:flex;align-items:center;gap:8px;flex-wrap:wrap}.banner-count{display:grid;place-items:center;min-width:18px;height:18px;padding:0 4px;border-radius:5px;background:var(--surface-selected);font-size:11px;color:var(--text-1)}@media(max-width:700px){.connection-banner{padding:12px 16px;gap:10px;flex-wrap:wrap}.mobile-stale-banner{display:flex;background:var(--warn-weak);border-color:var(--warn-border);color:var(--warn)}.mobile-stale-banner span{color:var(--warn)}}
.scope-banner{padding:10px 30px;border-bottom:1px solid var(--border);color:var(--text-2);background:var(--panel);font-size:12px}.shell{display:flex;height:100vh;height:100dvh;overflow:hidden}.main{flex:1;min-width:0;min-height:0;display:flex;flex-direction:column}.content{flex:1;min-height:0;overflow:auto;overscroll-behavior:contain;scrollbar-gutter:stable}.content:focus{outline:0}.skip-link{position:fixed;left:220px;top:-100px;z-index:400;padding:10px;background:var(--panel);border:1px solid var(--border);border-radius:8px}.skip-link:focus{top:8px}
.shell-navigation{display:contents}.content.log-content{display:flex;flex-direction:column;overflow:hidden}.log-content>.connection-banner,.log-content>.scope-banner{flex-shrink:0}.log-content:deep(.log-workspace-page){flex:1;min-height:0;height:auto}
</style>
