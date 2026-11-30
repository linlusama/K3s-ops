<script lang="ts">
const openDrawers: HTMLElement[]=[]
let previousBodyOverflow=''
let previousShellInert=false
function syncDrawers(){openDrawers.forEach((el,i)=>{
 const inactive=i!==openDrawers.length-1,mask=el.closest<HTMLElement>('.mask')
 el.inert=inactive
 if(mask){mask.inert=inactive;mask.style.zIndex=String(100+i);mask.style.pointerEvents=inactive?'none':'auto'}
})}
</script>
<script setup lang="ts">
import { ref, watch, onUnmounted, nextTick, useId } from 'vue'
import OpsIcon from './OpsIcon.vue'
const props=withDefaults(defineProps<{open:boolean;title:string;subtitle?:string;wide?:boolean;fullscreen?:boolean;newTabHref?:string}>(),{wide:false})
const emit=defineEmits<{close:[]}>()
const drawerRef=ref<HTMLElement>(),titleId=useId()
let registered:HTMLElement|undefined,returnTo:HTMLElement|null=null
function focusable(){return [...(drawerRef.value?.querySelectorAll<HTMLElement>('button:not(:disabled),a[href],input:not(:disabled),select:not(:disabled),textarea:not(:disabled),[tabindex="0"]')||[])].filter(el=>el.getClientRects().length>0&&!el.closest('[inert]'))}
function onKey(e:KeyboardEvent){
  if(openDrawers.at(-1)!==registered)return
  if(e.key==='Escape'){e.preventDefault();emit('close')}
  if(e.key==='Tab'){const els=focusable(),first=els[0],last=els.at(-1);if(!first){e.preventDefault();drawerRef.value?.focus();return}if(e.shiftKey&&(document.activeElement===first||!els.includes(document.activeElement as HTMLElement))){e.preventDefault();last?.focus()}else if(!e.shiftKey&&(document.activeElement===last||!els.includes(document.activeElement as HTMLElement))){e.preventDefault();first.focus()}}
}
function release(){
  window.removeEventListener('keydown',onKey)
  if(!registered)return
  const wasTop=openDrawers.at(-1)===registered
  const closingMask=registered.closest<HTMLElement>('.mask');if(closingMask){closingMask.inert=true;closingMask.style.pointerEvents='none'}
  const index=openDrawers.indexOf(registered);if(index>=0)openDrawers.splice(index,1)
  registered=undefined;syncDrawers()
  if(!openDrawers.length){document.body.style.overflow=previousBodyOverflow;const shell=document.querySelector<HTMLElement>('.shell');if(shell)shell.inert=previousShellInert}
  if(wasTop&&returnTo?.isConnected&&!returnTo.closest('[inert]'))returnTo.focus({preventScroll:true})
}
watch(()=>props.open,async v=>{
  if(!v){release();return}
  returnTo=document.activeElement as HTMLElement
  await nextTick();if(!props.open||!drawerRef.value)return
  if(!openDrawers.length){previousBodyOverflow=document.body.style.overflow;document.body.style.overflow='hidden';const shell=document.querySelector<HTMLElement>('.shell');previousShellInert=shell?.inert||false;if(shell)shell.inert=true}
  registered=drawerRef.value;openDrawers.push(registered);syncDrawers();window.addEventListener('keydown',onKey);drawerRef.value.focus({preventScroll:true})
},{immediate:true})
onUnmounted(release)
</script>
<template>
  <Teleport to="body"><Transition name="drawer-motion"><div v-if="open" class="mask" @click.self="emit('close')"><section ref="drawerRef" class="drawer" :class="{wide,fullscreen}" role="dialog" aria-modal="true" :aria-labelledby="titleId" tabindex="-1"><header><div><h2 :id="titleId" class="title">{{title}}</h2><p v-if="subtitle" class="subtitle">{{subtitle}}</p></div><a v-if="newTabHref" class="btn" :href="newTabHref" target="_blank" rel="noopener noreferrer" :aria-label="'在新页签打开'+title" title="在新页签打开">新页签<OpsIcon name="external" :size="15"/></a><button class="btn icon-btn" aria-label="关闭对话框" @click="emit('close')"><OpsIcon name="close" :size="17" /></button></header><div class="body" :class="{'fill-body':fullscreen}"><slot /></div><footer v-if="$slots.footer"><slot name="footer" /></footer></section></div></Transition></Teleport>
</template>
<style scoped>
.drawer>header>div:first-child{flex:1;min-width:0}.drawer>header>.btn{flex-shrink:0}.drawer>header{gap:9px}

.mask{position:fixed;inset:0;background:var(--scrim);backdrop-filter:blur(5px);z-index:100;display:flex;justify-content:flex-end}.drawer{width:min(640px,94vw);height:100%;background:var(--panel);border-left:1px solid var(--border);box-shadow:var(--drawer-shadow);display:flex;flex-direction:column;min-height:0;outline:0}.drawer.wide{width:min(1040px,96vw)}header{display:flex;justify-content:space-between;align-items:flex-start;padding:25px 26px 23px;border-bottom:1px solid var(--border);gap:20px;flex-shrink:0}.title{font-size:21px;letter-spacing:-.5px;font-weight:650;margin:0;overflow-wrap:anywhere}.subtitle{color:var(--text-2);font-size:13px;margin:8px 0 0;overflow-wrap:anywhere;line-height:1.7}.body{flex:1;min-height:0;overflow:auto;overscroll-behavior:contain;padding:25px 26px}.body:deep(table){min-width:520px}footer{flex-shrink:0;padding:17px 26px;border-top:1px solid var(--border);display:flex;justify-content:space-between;flex-wrap:wrap;gap:12px;background:var(--panel)}.drawer-motion-enter-active,.drawer-motion-leave-active{transition:opacity 200ms}.drawer-motion-enter-active .drawer,.drawer-motion-leave-active .drawer{transition:transform 260ms var(--ease)}.drawer-motion-enter-from,.drawer-motion-leave-to{opacity:0}.drawer-motion-enter-from .drawer,.drawer-motion-leave-to .drawer{transform:translateX(35px)}
@media(max-width:700px){.drawer,.drawer.wide{width:100vw;border:0}header{padding:21px 20px}.body{padding:22px 20px}footer{padding:16px 20px}}
.drawer.fullscreen{width:100vw;border-left:0}.drawer.fullscreen>header{padding:16px 20px}.drawer.fullscreen .title{font-size:18px}.drawer.fullscreen .subtitle{margin-top:5px;font-size:11px}.fill-body{display:flex;flex-direction:column;overflow:hidden;padding:16px 20px}.fill-body:deep(.log-search),.fill-body:deep(.logviewer){flex:1;min-height:0;height:100%}@media(max-width:650px){.drawer.fullscreen>header{padding:13px 14px}.fill-body{padding:10px}}
</style>
