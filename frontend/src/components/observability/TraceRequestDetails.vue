<script setup lang="ts">
import type {TraceRequest} from '../../api/observability'
import {copyText} from '../../utils/clipboard'
import {toast} from '../../utils/toast'
import OpsIcon from '../common/OpsIcon.vue'
defineProps<{request?:TraceRequest}>()
async function copy(value:string){try{await copyText(value);toast('参数已复制','ok')}catch{toast('复制失败，请手动选择参数','error')}}
</script>
<template>
 <section class="request-details" aria-label="请求参数"><div class="request-heading"><h4>请求参数</h4><span>来自当前调用实际采集的数据</span></div>
  <template v-if="request"><div v-if="request.url||request.method" class="request-url"><b v-if="request.method">{{request.method}}</b><code>{{request.url||'未上报请求地址'}}</code><span v-if="request.statusCode">HTTP {{request.statusCode}}</span></div>
   <template v-if="request.body||!request.parameters.length||request.bodyState!=='notCaptured'">
   <div class="body-heading"><h5>请求体 / 调用入参</h5><button v-if="request.body" class="btn" @click="copy(request.body)"><OpsIcon name="copy" :size="12"/>复制请求体</button></div><p v-if="request.bodySource==='decoded-argument'" class="request-source-note">此内容为服务框架已解析的 JSON 入参，字段名和默认值可能与客户端原始报文不同。</p><pre v-if="request.body" class="request-body mono">{{request.body}}</pre><p v-else class="request-empty">{{request.bodyState==='tooLarge'?'请求体超过展示范围，未显示原文。':request.bodyState==='unavailable'?'探针上报的内容无法解析或已被截断，未显示原文。':'此调用未上报请求体。'}}</p>
   </template>
   <h5 v-if="request.parameters.length||!request.body">Query / 表单参数</h5><div v-if="request.parameters.length" class="parameter-table"><table class="data"><thead><tr><th>参数名</th><th>参数值</th><th>来源</th><th>操作</th></tr></thead><tbody><tr v-for="(p,i) in request.parameters" :key="p.source+p.name+i"><td><code>{{p.name}}</code></td><td><code :class="{'masked-value':p.redacted}">{{p.value}}</code></td><td>{{p.source==='query'?'URL Query':'探针入参'}}</td><td><button class="btn" :aria-label="'复制参数 '+p.name" @click="copy(p.value)"><OpsIcon name="copy" :size="12"/>复制</button></td></tr></tbody></table></div><p v-else-if="!request.body" class="request-empty">{{request.parameterState==='incomplete'?'探针参数内容不完整或格式无法识别。':'此调用未上报 Query / 表单参数，可能未传参或未启用采集。'}}</p>
   <p v-if="request.truncated" class="request-note" role="status">部分采集内容达到长度或数量限制，展示可能不完整。</p>
  </template><p v-else class="request-empty">该调用没有上报可展示的请求参数。</p>
  <p class="request-footnote">敏感字段值已隐藏；未采集的历史参数无法补回。</p>
 </section>
</template>
<style scoped>
.request-details{margin-top:20px;padding-top:19px;border-top:1px solid var(--border)}.request-heading,.body-heading{display:flex;align-items:center;justify-content:space-between;gap:10px}.request-heading h4{font-size:13px;margin:0;font-weight:550}.request-heading>span{font-size:10px;color:var(--text-2)}.request-details h5{font-size:11px;font-weight:550;margin:20px 0 10px}.request-url{display:flex;align-items:flex-start;gap:9px;flex-wrap:wrap;background:var(--bg);border:1px solid var(--border);padding:11px 12px;border-radius:8px;margin:14px 0 0}.request-url b{font-size:10px;padding-top:2px}.request-url code{font-size:11px;line-height:1.8;overflow-wrap:anywhere;flex:1;min-width:0}.request-url>span{font-size:10px;color:var(--text-2);padding-top:2px}.parameter-table{border:1px solid var(--border);border-radius:8px;overflow:auto}.parameter-table table{min-width:480px}.parameter-table th,.parameter-table td{font-size:11px;padding:10px 12px;vertical-align:top}.parameter-table code{font-size:11px;white-space:pre-wrap;overflow-wrap:anywhere}.parameter-table td:nth-child(2){max-width:350px}.request-details .btn{font-size:10px;min-height:28px;white-space:nowrap}.masked-value{color:var(--text-2)}.body-heading h5{margin-bottom:10px}.body-heading .btn{margin-top:10px}.request-body{font-size:11px;line-height:1.9;white-space:pre-wrap;overflow-wrap:anywhere;max-height:370px;overflow:auto;margin:0;background:var(--bg);border:1px solid var(--border);border-radius:8px;padding:13px}.request-empty{font-size:11px;line-height:1.9;color:var(--text-2);padding:13px;background:var(--bg);border-radius:8px;margin:0}.request-footnote,.request-note,.request-source-note{font-size:10px;line-height:1.8;color:var(--text-2);margin:13px 0 0}.request-note{color:var(--warn)}@media(max-width:700px){.request-heading{align-items:flex-start;flex-direction:column}.request-url code{flex-basis:calc(100% - 55px)}.request-url>span{margin-left:0}.parameter-table td:nth-child(2){max-width:250px}}
</style>
