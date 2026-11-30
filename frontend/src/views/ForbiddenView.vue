<script setup lang="ts">
import { useAuthStore } from '../stores/auth'
const location=window.location
const auth=useAuthStore()
</script>
<template><div class="page-container"><div class="panel" style="padding:40px"><h2>尚未分配页面权限</h2><p class="text-2">请联系管理员为 {{auth.username}} 分配角色或调整访问权限。</p><button class="btn" @click="auth.restore(true).then(()=>location.reload())">重新检查权限</button></div></div></template>
