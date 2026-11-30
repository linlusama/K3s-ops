<script setup lang="ts">
import OpsIcon from './OpsIcon.vue'
defineProps<{message:string;busy?:boolean;stale?:boolean}>()
defineEmits<{retry:[]}>()
</script>
<template><div v-if="message" class="read-failure" role="alert"><OpsIcon name="alert" :size="18"/><div><strong>数据更新未完成</strong><p>{{message}}</p><small v-if="stale">当前结果可能不完整或尚未更新，请重试后核对。</small></div><button class="btn" :disabled="busy" @click="$emit('retry')">{{busy?'正在读取…':'重试读取'}}</button></div></template>
<style scoped>.read-failure{display:flex;align-items:flex-start;gap:12px;border:1px solid var(--border);border-radius:11px;background:var(--panel);padding:15px 17px;margin:16px 0}.read-failure>svg{flex-shrink:0;color:var(--warn);margin-top:2px}.read-failure>div{flex:1;min-width:0}.read-failure strong{font-size:13px;font-weight:600}.read-failure p{font-size:12px;line-height:1.7;margin:6px 0 0;color:var(--text-2);overflow-wrap:anywhere}.read-failure small{display:block;font-size:11px;line-height:1.7;margin-top:5px;color:var(--text-2)}.read-failure .btn{flex-shrink:0;font-size:12px}@media(max-width:650px){.read-failure{flex-wrap:wrap}.read-failure .btn{margin-left:30px}}
</style>
