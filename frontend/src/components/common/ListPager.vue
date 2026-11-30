<script setup lang="ts">
import { computed } from 'vue'
import OpsIcon from './OpsIcon.vue'
const props=withDefaults(defineProps<{page:number;total:number;size?:number}>(),{size:20})
const emit=defineEmits<{'update:page':[page:number]}>()
const pages=computed(()=>Math.max(1,Math.ceil(props.total/props.size)))
const current=computed(()=>Math.max(1,Math.min(props.page,pages.value)))
</script>
<template><nav v-if="total" class="list-pager" aria-label="列表分页"><span>显示 {{(current-1)*size+1}}–{{Math.min(current*size,total)}} / {{total}} 条</span><div v-if="pages>1"><button class="btn" :disabled="current<=1" aria-label="上一页" @click="emit('update:page',current-1)"><OpsIcon name="left" :size="14" />上一页</button><span>{{current}} / {{pages}}</span><button class="btn" :disabled="current>=pages" aria-label="下一页" @click="emit('update:page',current+1)">下一页<OpsIcon name="right" :size="14" /></button></div></nav></template>
<style scoped>.list-pager{display:flex;align-items:center;justify-content:space-between;gap:12px;padding:15px 0;font-size:12px;color:var(--text-2)}.list-pager>div{display:flex;align-items:center;gap:12px}.list-pager .btn{min-height:34px;font-size:12px}@media(max-width:480px){.list-pager{flex-wrap:wrap}}</style>
