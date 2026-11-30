<script setup lang="ts">
import { computed } from 'vue'
import type { Severity } from '../../api/types'
import OpsIcon from './OpsIcon.vue'
const props=withDefaults(defineProps<{severity:Severity|string;label?:string;size?:number;running?:boolean}>(),{size:16,running:false})
const tone=computed(()=>['ok','healthy'].includes(props.severity)?'ok':['warning','degraded'].includes(props.severity)?'warning':['danger','down'].includes(props.severity)?'danger':'unknown')
const animated=computed(()=>props.running||!!props.label&&/构建中|排队中|验证中|执行中|发布中|预检中/.test(props.label))
const text=computed(()=>props.label||({ok:'正常',warning:'需关注',danger:'异常',unknown:'未知'}[tone.value]))
</script>
<template><span class="status-dot" :class="`sev-${tone}`" :aria-label="text" :title="text"><OpsIcon :name="animated?'loader':tone==='ok'?'check':tone==='danger'?'circle':tone==='warning'?'alert':'circle'" :size="size" :class="{'is-spinning':animated}" /><span v-if="label">{{label}}</span></span></template>
<style scoped>.status-dot{display:inline-flex;align-items:center;gap:6px;white-space:nowrap;font-size:13px;line-height:1.5}</style>
