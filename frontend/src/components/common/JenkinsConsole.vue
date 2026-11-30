<script setup lang="ts">
import {onUnmounted,ref,watch} from 'vue'
import {api} from '../../api/http'
import {safeWebUrl} from '../../utils/resourceEntries'
import OpsIcon from './OpsIcon.vue'
const props=withDefaults(defineProps<{source:string;active?:boolean;href?:string}>(),{active:false,href:''})
const text=ref(''),cursor=ref(0),busy=ref(false),error=ref(''),more=ref(false),follow=ref(true),pausedForSize=ref(false),waiting=ref(false),body=ref<HTMLElement>()
let generation=0,timer:ReturnType<typeof setTimeout>|undefined,controller:AbortController|undefined,disposed=false
function stop(){if(timer)clearTimeout(timer);timer=undefined}
async function load(reset=false,nextWindow=false){
 if(busy.value||!props.source)return;stop();controller?.abort();controller=new AbortController();const ticket=generation
 if(reset){cursor.value=0;text.value='';pausedForSize.value=false}if(nextWindow){text.value='';pausedForSize.value=false}
 busy.value=true;error.value=''
 try{const result=await api<{text:string;start:number;next:number;more:boolean;waiting?:boolean}>(props.source+(props.source.includes('?')?'&':'?')+'start='+cursor.value,{signal:controller.signal});if(disposed||ticket!==generation)return
  const data=result.data;text.value+=data.text;cursor.value=data.next;more.value=data.more;waiting.value=!!data.waiting;pausedForSize.value=text.value.length>=2*1024*1024
  if(follow.value&&body.value)body.value.scrollTop=body.value.scrollHeight
  if(!pausedForSize.value&&(data.more||follow.value&&props.active))timer=setTimeout(()=>void load(),data.more?200:4000)
 }catch(e){if(!disposed&&ticket===generation)error.value=(e as Error).message}
 finally{if(!disposed&&ticket===generation)busy.value=false}
}
watch(()=>props.source,()=>{generation++;stop();controller?.abort();busy.value=false;text.value='';cursor.value=0;error.value='';pausedForSize.value=false;void load()},{immediate:true})
watch(follow,v=>{stop();if(v&&!pausedForSize.value)void load()})
onUnmounted(()=>{disposed=true;generation++;stop();controller?.abort()})
</script>
<template><section class="jenkins-console" aria-label="Jenkins 构建日志"><header><div><h3><OpsIcon name="terminal" :size="15"/>Jenkins 构建日志</h3><small>当前构建的原始输出 · 已读取 {{Math.ceil(cursor/1024)}} KiB</small></div><div><label v-if="active"><input v-model="follow" type="checkbox"/>跟随输出</label><button class="btn" :disabled="busy" @click="load(true)"><OpsIcon name="refresh" :class="{'is-spinning':busy}" :size="13"/>重新加载</button><a v-if="safeWebUrl(href)" class="btn" :href="safeWebUrl(href)" target="_blank" rel="noopener noreferrer">Jenkins 完整日志<OpsIcon name="external" :size="13"/></a></div></header><p v-if="error" class="inline-note error-note" role="alert">{{error}}<button class="btn" :disabled="busy" @click="load()">重试当前段</button></p><pre ref="body" class="console-output" tabindex="0" aria-label="构建日志输出">{{text||(busy?'正在读取日志…':waiting?'等待 Jenkins 分配构建号后显示日志。':'当前构建暂无日志输出。')}}</pre><footer><span v-if="pausedForSize">本屏已加载约 2 MiB，可继续读取下一段；完整输出保留在 Jenkins。</span><span v-else>{{busy?'读取中…':more?'还有后续日志。':active?'已读取当前输出。':'已读取到日志末尾。'}}</span><button v-if="more||pausedForSize" class="btn" :disabled="busy" @click="load(false,pausedForSize)">读取{{pausedForSize?'下一段':'更多'}}<OpsIcon name="right" :size="13"/></button></footer></section></template>
<style scoped>
.jenkins-console{margin-top:24px;border:1px solid var(--border);border-radius:11px;overflow:hidden}.jenkins-console>header{display:flex;align-items:center;justify-content:space-between;gap:14px;flex-wrap:wrap;padding:16px 17px;background:var(--panel)}.jenkins-console h3{display:flex;align-items:center;gap:7px;margin:0;font-size:13px}.jenkins-console small{display:block;margin-top:6px;font-size:10px;color:var(--text-2)}.jenkins-console header>div:last-child{display:flex;align-items:center;gap:8px;flex-wrap:wrap}.jenkins-console label{display:flex;gap:5px;align-items:center;font-size:11px;color:var(--text-2)}.jenkins-console .btn{font-size:11px;min-height:31px;white-space:nowrap}.console-output{margin:0;max-height:390px;min-height:120px;overflow:auto;padding:17px 18px;background:#22272f;color:#edf0f4;font:11px/1.85 var(--mono);white-space:pre-wrap;overflow-wrap:anywhere;tab-size:2}.jenkins-console footer{display:flex;align-items:center;gap:12px;justify-content:space-between;padding:11px 16px;font-size:10px;line-height:1.8;color:var(--text-2);flex-wrap:wrap}.jenkins-console .error-note{margin:8px 12px}
</style>
