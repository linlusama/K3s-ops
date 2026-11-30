<script setup lang="ts">
import type { ResourceEntry } from '../../utils/resourceEntries'
import { copyText } from '../../utils/clipboard'
import { toast } from '../../utils/toast'
import OpsIcon from './OpsIcon.vue'
defineProps<{ entry: ResourceEntry; details?: boolean; showService?: boolean; compact?: boolean }>()
async function copy(value: string) {
  try { await copyText(value); toast('连接地址已复制', 'ok') }
  catch { toast('无法自动复制，请选中地址手动复制。', 'error') }
}
</script>

<template>
  <div class="connection-row" :class="{'client-connection':!entry.href,compact}">
    <div class="connection-label"><span class="protocol-badge">{{entry.protocol}}</span><span>{{entry.accessType==='ingress'?'Ingress':'NodePort'}}</span><span v-if="entry.portName" class="port-name">{{entry.portName}}</span><span v-if="entry.aliasFor" class="alias-tag">兼容入口</span></div>
    <div class="connection-main"><code :title="entry.address">{{entry.address}}</code><div class="connection-actions"><a v-if="entry.href" class="btn" :href="entry.href" target="_blank" rel="noopener noreferrer" :aria-label="'打开 '+entry.name+' 的 '+entry.protocol+' 地址'" :title="'打开 '+entry.address"><OpsIcon name="external" :size="14" /><span>打开</span></a><button class="btn" :aria-label="'复制 '+entry.name+' 的 '+entry.protocol+' 地址 '+entry.address" :title="'复制 '+entry.address" @click="copy(entry.address)"><OpsIcon name="copy" :size="14" /><span>复制</span></button></div></div>
    <div class="connection-meta"><span v-if="entry.nodePort">端口 {{entry.nodePort}} → {{entry.servicePort}}</span><span v-else-if="entry.servicePort">Service 端口 {{entry.servicePort}}</span><span v-if="showService || details">Service：{{entry.name}}</span><span v-if="!entry.href">使用客户端连接</span></div>
    <template v-if="details"><div v-if="entry.clusterDNS" class="internal-address"><span>集群内地址</span><code>{{entry.clusterDNS}}</code><button class="btn" :aria-label="'复制集群内地址 '+entry.clusterDNS" @click="copy(entry.clusterDNS)"><OpsIcon name="copy" :size="13" /></button></div><p v-if="entry.aliasFor" class="connection-note">兼容入口 → {{entry.aliasFor}}</p><p v-if="entry.note" class="connection-note">{{entry.note}}</p></template>
  </div>
</template>

<style scoped>
.connection-row{min-width:0;padding:13px 0}.connection-row+.connection-row{border-top:1px solid var(--border)}.connection-label{display:flex;align-items:center;gap:7px;flex-wrap:wrap;font-size:11px;color:var(--text-2);margin-bottom:8px}.protocol-badge{background:var(--info-weak);color:var(--info);border:1px solid var(--info-border);border-radius:5px;padding:2px 6px;font-weight:600;line-height:1.4}.client-connection .protocol-badge{background:var(--rpc-weak);border-color:var(--rpc-border);color:var(--rpc)}.port-name{font-family:ui-monospace,SFMono-Regular,monospace}.alias-tag{font-size:10px;border:1px solid var(--border);border-radius:4px;padding:1px 5px}.connection-main{display:flex;align-items:flex-start;gap:8px}.connection-main>code{min-width:0;flex:1;background:var(--surface-subtle);border:1px solid var(--border);border-radius:6px;padding:8px 9px;font:12px/1.6 ui-monospace,SFMono-Regular,monospace;color:var(--text-2);overflow-wrap:anywhere;user-select:all}.connection-actions{display:flex;flex-shrink:0;gap:5px}.connection-actions .btn{padding:7px;min-height:37px;font-size:11px;gap:4px}.connection-meta{display:flex;gap:6px 12px;flex-wrap:wrap;font-size:11px;line-height:1.6;color:var(--text-2);margin-top:6px;overflow-wrap:anywhere}.internal-address{display:flex;align-items:center;gap:8px;flex-wrap:wrap;margin-top:12px;font-size:11px;color:var(--text-2)}.internal-address code{flex:1;min-width:120px;overflow-wrap:anywhere;user-select:all;color:var(--text-1)}.internal-address .btn{padding:5px;min-height:26px}.connection-note{font-size:12px;line-height:1.8;color:var(--text-2);margin:9px 0 0;overflow-wrap:anywhere}@media(max-width:850px){.connection-main{flex-wrap:wrap}.connection-main>code{flex-basis:100%}.connection-actions{margin-left:auto}.connection-actions .btn{min-height:33px;padding:6px 9px}}
.connection-row.compact{height:72px;padding:8px 0}.compact .connection-label{flex-wrap:nowrap;overflow:hidden;white-space:nowrap;margin-bottom:5px;font-size:10px;gap:6px;line-height:15px}.compact .protocol-badge{padding:0 5px;line-height:16px;font-size:10px}.compact .port-name{overflow:hidden;text-overflow:ellipsis}.compact .connection-main{flex-wrap:nowrap;align-items:center;gap:6px}.compact .connection-main>code{flex-basis:auto;white-space:nowrap;text-overflow:ellipsis;overflow:hidden;font-size:11px;padding:6px 8px;line-height:17px}.compact .connection-actions{margin:0;gap:4px}.compact .connection-actions .btn{width:29px;height:29px;min-height:29px;padding:5px;gap:0}.compact .connection-actions span,.compact .connection-meta{display:none}</style>
