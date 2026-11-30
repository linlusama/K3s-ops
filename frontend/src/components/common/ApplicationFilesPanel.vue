<script setup lang="ts">
import {computed,nextTick,onUnmounted,ref,watch} from 'vue'
import {applicationFilesApi,type ApplicationFile,type ApplicationFileContent,type ApplicationFileIndex,type ApplicationFileRevealPurpose,type ApplicationFileSource,type ApplicationFileTarget} from '../../api/applicationFiles'
import {resourceApi} from '../../api/endpoints'
import {useAuthStore} from '../../stores/auth'
import {copyText} from '../../utils/clipboard'
import {toast} from '../../utils/toast'
import {fmtDateTime} from '../../utils/format'
import SearchField from './SearchField.vue'
import OpsIcon from './OpsIcon.vue'
import OpsSelect from './OpsSelect.vue'
const props=defineProps<{target:ApplicationFileTarget;view:'config'|'runtime'}>()
const auth=useAuthStore(),source=ref<ApplicationFileSource>(props.view),index=ref<ApplicationFileIndex>(),content=ref<ApplicationFileContent>(),selectedId=ref(''),query=ref(''),find=ref(''),matchIndex=ref(0),loading=ref(false),reading=ref(false),error=ref(''),fileError=ref(''),code=ref<HTMLTextAreaElement>(),gutter=ref<HTMLElement>(),copied=ref(false)
const findStarted=ref(false)
let generation=0,readVersion=0,disposed=false,copyTimer:ReturnType<typeof setTimeout>|undefined,keyTimer:ReturnType<typeof setTimeout>|undefined
// 明文预取：点开含敏感值的文件时就按权限取回真实值，只放在普通变量里（不进响应式状态、不进 DOM），
// 这样点击「复制」时能在用户手势内同步写入剪贴板——http 页面下 document.execCommand('copy') 依赖手势，Mac/Windows 一致。
let revealed:{id:string;value:string;encoding:string}|undefined
const revealedReady=ref(false),revealError=ref(''),copiedKey=ref(''),copyingKey=ref(''),manual=ref<{label:string;value:string}|undefined>(),manualField=ref<HTMLInputElement>()
const identity=computed(()=>[props.target.namespace,props.target.kind,props.target.name].join('/'))
const selected=computed(()=>index.value?.files.find(f=>f.id===selectedId.value))
const filtered=computed(()=>{const needle=query.value.trim().toLocaleLowerCase();return (index.value?.files||[]).filter(f=>!needle||[f.name,f.kind,f.resource,f.key,...f.usages].join(' ').toLocaleLowerCase().includes(needle))})
const lineNumbers=computed(()=>Array.from({length:Math.min(20000,(content.value?.content||'').split('\n').length)},(_,i)=>i+1).join('\n'))
const matches=computed(()=>{
 if(!find.value||!content.value)return []
 const escaped=find.value.replace(/[.*+?^${}()|[\]\\]/g,'\\$&'),re=new RegExp(escaped,'giu'),positions:number[]=[]
 for(const m of content.value.content.matchAll(re)){positions.push(m.index!);if(positions.length>=1000)break}
 return positions
})
const canExport=computed(()=>!!content.value&&!reading.value&&content.value.id===selectedId.value)
const canReveal=computed(()=>auth.can('secrets.reveal'))
// 可按文件取明文：Secret 单键（卷挂载 items）、ConfigMap 键或整体、Nacos 配置；集群资源清单不开放。
const revealable=computed(()=>{const s=selected.value,c=content.value;return !!s&&!!c&&c.redacted&&(s.kind==='Secret'?!!s.key:s.kind==='ConfigMap'||s.kind==='Nacos')})
// envFrom / secretKeyRef 引用的整体 Secret 以键名清单展示：逐键提供复制，不提供“一键导出全部明文”。
const secretKeys=computed(()=>{const s=selected.value,c=content.value;if(!s||!c||s.kind!=='Secret'||s.key||!c.redacted)return[];const keys:string[]=[];for(const m of c.content.matchAll(/^\s+([^\s:"#']+):\s*"?\[REDACTED\]"?\s*$/gm))if(!keys.includes(m[1]!))keys.push(m[1]!);return keys})
async function load(){
 const ticket=++generation;++readVersion;loading.value=true;reading.value=false;error.value='';fileError.value='';content.value=undefined;index.value=undefined;copied.value=false
 const old=selectedId.value
 try{
  const result=await applicationFilesApi.list({...props.target},source.value)
  if(disposed||ticket!==generation)return
  index.value=result
  const first=result.files.find(f=>f.id===old)||result.files.find(f=>f.available)||result.files[0]
  selectedId.value=first?.id||''
  if(first)void choose(first)
 }catch(e){if(!disposed&&ticket===generation)error.value=(e as Error).message}
 finally{if(!disposed&&ticket===generation)loading.value=false}
}
async function choose(file:ApplicationFile){
 const ticket=generation,version=++readVersion,target={...props.target},from=source.value
 selectedId.value=file.id;content.value=undefined;fileError.value='';find.value='';copied.value=false;reading.value=false
 revealed=undefined;revealedReady.value=false;revealError.value='';manual.value=undefined;copiedKey.value=''
 if(!file.available){fileError.value=file.reason||'此配置源不在当前读取权限内';return}
 reading.value=true
 try{
  const result=await applicationFilesApi.read(target,from,file.id)
  if(disposed||ticket!==generation||version!==readVersion)return
  content.value=result
  void prefetch(result.id)
 }catch(e){if(!disposed&&ticket===generation&&version===readVersion)fileError.value=(e as Error).message}
 finally{if(!disposed&&ticket===generation&&version===readVersion)reading.value=false}
}
async function prefetch(id:string){
 if(!revealable.value||!canReveal.value)return
 const ticket=generation,version=readVersion,target={...props.target},from=source.value
 try{const r=await applicationFilesApi.reveal(target,from,id,'prefetch');if(disposed||ticket!==generation||version!==readVersion||content.value?.id!==id)return;revealed={id,value:r.value,encoding:r.encoding};revealedReady.value=true}
 catch(e){if(!disposed&&ticket===generation&&version===readVersion)revealError.value=(e as Error).message}
}
// 返回复制/下载要用的文本：预取命中时不经过网络；无权限或类型不开放时回退到脱敏内容并提示。
async function plaintext(id:string,shown:string,purpose:ApplicationFileRevealPurpose){
 if(revealed?.id===id)return {value:revealed.value,encoding:revealed.encoding}
 if(!revealable.value||!canReveal.value){if(canReveal.value||content.value?.redacted)toast('当前账号无权复制明文或此文件不开放明文；已改用脱敏内容','info');return {value:shown,encoding:'utf-8'}}
 try{const r=await applicationFilesApi.reveal({...props.target},source.value,id,purpose);return {value:r.value,encoding:r.encoding}}
 catch(e){toast(`${(e as Error).message}；已改用脱敏内容`,'error');return {value:shown,encoding:'utf-8'}}
}
// 写入剪贴板的值去掉末尾换行（Secret 值常带存储时混入的 \n，粘到请求头或 .env 里会导致鉴权失败）；其余内容原样保留。
function clipboardValue(value:string,encoding:string){const trimmed=encoding==='utf-8'&&/\r?\n$/.test(value);return {value:trimmed?value.replace(/(?:\r?\n)+$/,''):value,trimmed}}
async function writeClipboard(label:string,value:string,encoding:string){
 const text=clipboardValue(value,encoding)
 try{await copyText(text.value);if(text.trimmed)toast(`${label}已去掉值末尾的换行`,'info');return true}
 catch(e){manual.value={label,value:text.value};await nextTick();manualField.value?.focus();manualField.value?.select();toast(`${(e as Error).message}已放进下方输入框，请按 ⌘C / Ctrl+C 复制。`,'error');return false}
}
function chooseId(id:string){const file=index.value?.files.find(f=>f.id===id);if(file)void choose(file)}
function changeSource(next:ApplicationFileSource){source.value=next;query.value='';selectedId.value='';void load()}
watch(()=>props.view,view=>{source.value=view;query.value='';selectedId.value='';void load()})
watch(identity,()=>{source.value=props.view;selectedId.value='';query.value='';void load()},{immediate:true})
function syncScroll(){if(code.value&&gutter.value)gutter.value.scrollTop=code.value.scrollTop}
async function jump(direction=0){
 if(!matches.value.length||!code.value)return
 matchIndex.value=findStarted.value?(matchIndex.value+direction+matches.value.length)%matches.value.length:direction<0?matches.value.length-1:0
 findStarted.value=true
 await nextTick();const position=matches.value[matchIndex.value]!,field=code.value
 field.focus({preventScroll:true});field.setSelectionRange(position,position+find.value.length)
 field.scrollTop=Math.max(0,(content.value!.content.slice(0,position).split('\n').length-3)*22);syncScroll()
}
watch(find,()=>{matchIndex.value=0;findStarted.value=false})
async function copy(){
 if(!canExport.value)return
 const ticket=generation,id=content.value!.id,text=await plaintext(id,content.value!.content,'copy')
 if(disposed||ticket!==generation||id!==selectedId.value)return
 if(!await writeClipboard('复制',text.value,text.encoding))return
 copied.value=true;clearTimeout(copyTimer);copyTimer=setTimeout(()=>copied.value=false,1800)
}
async function copySecretKey(key:string){
 const s=selected.value;if(!s||copyingKey.value)return
 if(!canReveal.value){toast('当前账号无权复制密钥明文，请联系管理员调整角色权限','error');return}
 copyingKey.value=key
 try{const r=await resourceApi.revealSecretKey(props.target.namespace,s.resource,key,'copy');if(await writeClipboard(`复制 ${key}：`,r.value,r.encoding)){copiedKey.value=key;clearTimeout(keyTimer);keyTimer=setTimeout(()=>copiedKey.value='',1800)}}
 catch(e){toast((e as Error).message,'error')}finally{copyingKey.value=''}
}
async function download(){
 if(!canExport.value)return
 const ticket=generation,id=content.value!.id,text=await plaintext(id,content.value!.content,'download')
 if(disposed||ticket!==generation||id!==selectedId.value)return
 const blob=new Blob([text.value],{type:'text/plain;charset=utf-8'}),url=URL.createObjectURL(blob),link=document.createElement('a')
 const name=content.value!.name.replace(/[\\/\u0000-\u001f]/g,'_')
 link.href=url;link.download=`${props.target.namespace}-${props.target.name}-${name}`;document.body.appendChild(link);link.click();link.remove();setTimeout(()=>URL.revokeObjectURL(url),1000)
}
onUnmounted(()=>{disposed=true;++generation;++readVersion;revealed=undefined;clearTimeout(copyTimer);clearTimeout(keyTimer)})
</script>

<template>
 <section class="application-files" :aria-label="view==='config'?'应用配置文件':'应用运行清单'">
  <div class="files-heading"><div><h3>{{view==='config'?'配置文件':'Kubernetes 清单'}}</h3><p>{{target.namespace}} / {{target.name}} <span>· 只读查看</span></p></div><button class="btn" :disabled="loading||reading" @click="load"><OpsIcon name="refresh" :size="14"/>刷新文件</button></div>
  <div v-if="view==='runtime'" class="source-switch segmented" aria-label="清单来源"><button :aria-pressed="source==='runtime'" @click="source!=='runtime'&&changeSource('runtime')">实际运行</button><button v-if="auth.can('jenkins.read')" :aria-pressed="source==='template'" @click="source!=='template'&&changeSource('template')">待发布模板</button></div>
  <p class="files-explanation">{{view==='config'?'按挂载和引用关系展示 ConfigMap、Secret 及已绑定的 Nacos 配置；镜像和数据卷内部文件不包含在此列表。':source==='runtime'?'取自当前环境的 Kubernetes API，展示工作负载、实际 Pod 和关联的服务、路由及数据卷定义。':'来自当前关联的 Jenkins 托管模板，执行时还会渲染发布参数；此处内容不代表已部署。'}}</p>
  <p v-if="error" class="file-error" role="alert">{{error}}<button class="btn" @click="load">重新加载</button></p>
  <p v-if="loading" class="file-placeholder" role="status">正在读取当前环境的文件关联…</p>
  <template v-else-if="index">
   <div class="files-filter"><SearchField class="search-field" v-model="query" label="搜索应用文件" placeholder="搜索文件、资源或挂载路径"/><span>{{index.files.length}} 项<span v-if="query"> · 匹配 {{filtered.length}}</span></span></div>
   <div v-if="!index.files.length" class="file-placeholder">{{source==='template'?'当前应用没有可展示的托管发布模板。':'当前环境未发现可读取的关联文件。'}}</div>
   <div v-else class="file-workspace">
    <nav class="file-list" aria-label="应用文件列表"><button v-for="file in filtered" :key="file.id" class="file-item" :class="{selected:file.id===selectedId}" :aria-current="file.id===selectedId?'true':undefined" :aria-label="'查看文件 '+file.name+' · '+file.resource" @click="choose(file)"><span class="file-kind">{{file.kind}}</span><strong>{{file.name}}</strong><small>{{file.resource}}{{file.key?' / '+file.key:''}}</small><small v-if="!file.available" class="restricted">{{file.reason}}</small></button><p v-if="!filtered.length" class="file-empty">没有匹配的文件</p></nav>
    <div class="file-mobile-select"><OpsSelect :model-value="selectedId" :options="filtered.map(f=>({value:f.id,label:f.name,description:f.kind+' · '+f.resource}))" label="选择应用文件" searchable @update:model-value="chooseId"/></div>
    <section class="file-detail" aria-label="文件预览">
     <template v-if="selected"><header class="file-title"><div><span class="file-kind">{{selected.kind}} · {{source==='runtime'?'实际运行':source==='template'?'待发布模板':'配置源'}}</span><h4>{{selected.name}}</h4></div><div class="file-actions"><button class="btn" :disabled="!canExport" @click="copy"><OpsIcon :name="copied?'check':'copy'" :size="14"/>{{copied?'已复制':'复制'}}</button><button class="btn" :disabled="!canExport" @click="download"><OpsIcon name="download" :size="14"/>下载</button></div></header>
      <ul v-if="selected.usages.length" class="file-usages"><li v-for="usage in selected.usages.slice(0,3)" :key="usage">{{usage}}</li></ul><details v-if="selected.usages.length>3" class="more-usages"><summary>查看其余 {{selected.usages.length-3}} 处引用</summary><ul class="file-usages"><li v-for="usage in selected.usages.slice(3)" :key="usage">{{usage}}</li></ul></details>
      <p v-if="reading" class="file-placeholder" role="status">正在读取文件正文…</p><p v-else-if="fileError" class="file-error" role="alert">{{fileError}}<button class="btn" @click="choose(selected)">重试</button></p>
      <template v-else-if="content"><div class="file-find"><SearchField class="search-field" v-model="find" label="搜索文件正文" placeholder="在文件中查找" @keydown.enter.prevent="jump(1)"/><span v-if="find" role="status">{{matches.length?`${matchIndex+1} / ${matches.length}${matches.length===1000?'+':''}`:'无匹配'}}</span><button class="btn icon-btn" :disabled="!matches.length" aria-label="上一个匹配" @click="jump(-1)"><OpsIcon name="left" :size="14"/></button><button class="btn icon-btn" :disabled="!matches.length" aria-label="下一个匹配" @click="jump(1)"><OpsIcon name="right" :size="14"/></button></div>
       <div class="code-view"><pre ref="gutter" class="line-numbers" aria-hidden="true">{{lineNumbers}}</pre><textarea ref="code" :value="content.content" readonly spellcheck="false" wrap="off" aria-label="文件正文" @scroll="syncScroll"/></div>
       <footer class="file-footnote"><span>{{content.language.toUpperCase()}}<span v-if="content.redacted"> · 预览已隐藏敏感值</span><span v-if="content.truncated"> · 内容已截断</span></span><span>读取于 {{fmtDateTime(content.readAt)}}</span></footer>
       <div v-if="secretKeys.length" class="secret-keys" role="group" aria-label="按键复制密钥明文"><span class="secret-keys-label">按键复制明文：</span><span v-for="k in secretKeys" :key="k" class="secret-key"><code>{{k}}</code><button v-if="canReveal" class="btn" :disabled="copyingKey===k" :aria-label="'复制 '+k+' 的值'" @click="copySecretKey(k)"><OpsIcon :name="copiedKey===k?'check':'copy'" :size="12"/>{{copiedKey===k?'已复制':copyingKey===k?'复制中':'复制'}}</button></span></div>
       <div v-if="manual" class="manual-copy" role="group" aria-label="手动复制明文"><input ref="manualField" readonly spellcheck="false" :value="manual.value" :aria-label="manual.label" @focus="($event.target as HTMLInputElement).select()"/><button class="btn" @click="manual=undefined">关闭</button></div>
       <p class="content-notice">{{content.notice}}</p>
       <p v-if="content.redacted&&revealable" class="content-notice" :class="{'reveal-blocked':!canReveal||!!revealError}">{{canReveal?(revealError||'复制和下载将使用明文（已按权限准备，操作会记录审计）。'):'当前账号无权复制明文；复制和下载将使用脱敏内容。'}}</p>
      </template>
     </template>
    </section>
   </div>
   <p v-for="warning in index.warnings" :key="warning" class="content-notice">{{warning}}</p>
  </template>
 </section>
</template>

<style scoped>
.application-files{padding:6px 0 16px;min-width:0}.files-heading{display:flex;align-items:center;justify-content:space-between;gap:16px;margin-bottom:18px}.files-heading h3{margin:0 0 7px;font-size:16px}.files-heading p{font-size:12px;color:var(--text-2);margin:0;overflow-wrap:anywhere}.files-heading>.btn{white-space:nowrap;flex-shrink:0}.files-explanation{font-size:12px;color:var(--text-2);line-height:1.85;margin:12px 0 18px}.files-filter{display:flex;gap:15px;align-items:center;justify-content:space-between;margin-bottom:14px}.files-filter>.search-field{max-width:410px;flex:1}.files-filter>span{font-size:12px;color:var(--text-2);white-space:nowrap}.source-switch{display:inline-flex}.file-workspace{display:grid;grid-template-columns:228px minmax(0,1fr);border:1px solid var(--border);border-radius:12px;overflow:hidden;background:var(--panel)}.file-list{padding:8px;background:var(--bg);border-right:1px solid var(--border);max-height:780px;overflow:auto}.file-item{display:flex;flex-direction:column;gap:7px;width:100%;text-align:left;border:1px solid transparent;border-radius:8px;background:transparent;padding:12px 11px;color:var(--text-1);cursor:pointer;transition:background 160ms,border-color 160ms;margin-bottom:4px}.file-item:hover{background:var(--panel)}.file-item.selected{background:var(--panel);border-color:var(--border);box-shadow:var(--shadow)}.file-item:focus-visible{outline:2px solid var(--primary);outline-offset:-2px}.file-item strong{font-size:12px;line-height:1.7;overflow-wrap:anywhere}.file-item small{font-size:10px;color:var(--text-2);line-height:1.6;overflow-wrap:anywhere}.file-kind{font-size:10px;font-weight:600;color:var(--text-2);letter-spacing:.2px}.file-detail{min-width:0;padding:18px}.file-title{display:flex;justify-content:space-between;align-items:center;gap:12px}.file-title h4{margin:7px 0 0;font-size:14px;overflow-wrap:anywhere}.file-title>div:first-child{min-width:0}.file-actions{display:flex;gap:7px;flex-shrink:0}.file-actions .btn{font-size:11px;padding:7px 10px;white-space:nowrap}.file-usages{padding:0;margin:13px 0;list-style:none;font-family:var(--mono,monospace);font-size:11px;line-height:1.9;color:var(--text-2);overflow-wrap:anywhere}.file-find{display:flex;align-items:center;gap:7px;margin:14px 0 10px}.file-find>.search-field{flex:1;min-width:80px}.file-find>span{font-size:11px;color:var(--text-2);white-space:nowrap}.file-find .btn{padding:6px}.code-view{display:flex;background:var(--surface-subtle);border:1px solid var(--border);border-radius:8px;overflow:hidden}.line-numbers,.code-view textarea{font:12px/22px var(--mono,ui-monospace,SFMono-Regular,Menlo,Consolas,monospace);margin:0;padding:13px 12px;box-sizing:border-box;height:460px}.line-numbers{width:48px;flex-shrink:0;text-align:right;color:var(--text-3);background:var(--surface-inset);overflow:hidden;user-select:none}.code-view textarea{display:block;min-width:0;width:100%;border:0;outline:0;color:var(--text-1);background:transparent;resize:vertical;min-height:240px;max-height:720px;tab-size:2}.code-view textarea:focus-visible{box-shadow:inset 0 0 0 2px var(--focus-halo)}.file-footnote{display:flex;flex-wrap:wrap;justify-content:space-between;gap:8px;font-size:10px;color:var(--text-2);line-height:1.8;margin-top:9px}.content-notice{font-size:11px;color:var(--text-2);line-height:1.85;overflow-wrap:anywhere;margin:12px 0 0}.file-placeholder{padding:32px 18px;text-align:center;border:1px dashed var(--border);border-radius:10px;color:var(--text-2);font-size:12px;line-height:1.9}.file-error{font-size:12px;line-height:1.9;padding:15px;background:var(--bg);border:1px solid var(--border);border-radius:8px;display:flex;gap:12px;align-items:center;justify-content:space-between}.file-empty{font-size:12px;color:var(--text-2);padding:15px}.file-mobile-select{display:none}.restricted{color:var(--warn)!important}@media(max-width:760px){.file-workspace{grid-template-columns:minmax(0,1fr)}.file-list{display:none}.file-mobile-select{display:block;padding:12px;border-bottom:1px solid var(--border);background:var(--bg)}.file-mobile-select :deep(.ops-select){width:100%;max-width:100%}.file-detail{padding:12px}.file-title{flex-wrap:wrap}.file-actions{margin-left:auto}.files-filter{gap:8px}.line-numbers{width:36px;padding-left:6px;padding-right:6px}.code-view textarea{height:390px}.file-error{flex-wrap:wrap}.file-find{flex-wrap:wrap}.file-find>.search-field{flex-basis:140px}}
.more-usages{font-size:11px;color:var(--text-2);margin:8px 0 13px}.more-usages summary{cursor:pointer}
.secret-keys{display:flex;flex-wrap:wrap;align-items:center;gap:8px;margin:10px 0 0;font-size:12px}.secret-keys-label{color:var(--text-2)}.secret-key{display:inline-flex;align-items:center;gap:6px;padding:3px 4px 3px 8px;border:1px solid var(--border);border-radius:8px;background:var(--bg)}.secret-key code{font-size:11px;overflow-wrap:anywhere}.secret-key .btn{padding:2px 7px;font-size:11px;min-height:0}
.manual-copy{display:flex;gap:8px;align-items:center;margin:10px 0 0}.manual-copy input{flex:1;min-width:0;font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:12px;padding:6px 8px;border:1px solid var(--border);border-radius:8px;background:var(--bg);color:var(--text-1)}
.reveal-blocked{color:var(--danger)}
</style>
