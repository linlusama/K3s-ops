<script setup lang="ts">
import {ref,watch} from 'vue'
import {useRoute,useRouter} from 'vue-router'
import SearchField from './SearchField.vue'
const route=useRoute(),router=useRouter(),q=ref('')
watch(()=>route.query.q,value=>{if(route.path==='/search')q.value=typeof value==='string'?value:''},{immediate:true})
function go(){const value=q.value.trim();if(value.length>=2)void router.push({path:'/search',query:{q:value}})}
</script>
<template><form class="global-search-input" role="search" @submit.prevent="go"><SearchField v-model="q" label="全局搜索" placeholder="搜应用、Pod、IP 或端口…" submit :minlength="2" @search="go"/></form></template>
<style scoped>.global-search-input{width:100%;margin:0}.global-search-input :deep(.ops-search){width:100%}</style>
