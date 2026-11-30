<script setup lang="ts">
import { ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useAuthStore } from '../stores/auth'
import ThemeSelect from '../components/common/ThemeSelect.vue'

const auth = useAuthStore()
const router = useRouter()
const route = useRoute()

const username = ref('admin')
const password = ref('')
const err = ref('')
const busy = ref(false)

async function submit() {
  if (!password.value) return
  busy.value = true
  err.value = ''
  try {
    await auth.login(username.value.trim(), password.value)
    router.push((route.query.redirect as string) || '/overview')
  } catch (e) {
    err.value = (e as Error).message || '登录失败'
  } finally {
    busy.value = false
  }
}

// 仅开发构建生效：#autologin=<密码> 便于截图/自动化验证（生产包中该分支被裁剪）
if (import.meta.env.DEV) {
  const m = location.hash.match(/autologin=([^&]+)/)
  const pass = m?.[1]
  if (pass) {
    password.value = decodeURIComponent(pass)
    void submit()
  }
}
</script>

<template>
  <div class="login-page">
    <div class="appearance"><ThemeSelect /></div>
    <form class="panel card" @submit.prevent="submit">
      <div class="brand"><span class="logo">K3</span> K3s Ops</div>
      <div class="sub text-2">登录业务与集群工作台</div>
      <label>
        <span>用户名</span>
        <input v-model="username" class="field" autocomplete="username" />
      </label>
      <label>
        <span>密码</span>
        <input v-model="password" type="password" class="field" autocomplete="current-password" autofocus />
      </label>
      <div v-if="err" class="err">{{ err }}</div>
      <button class="btn primary" type="submit" :disabled="busy || !password">{{ busy ? '正在登录…' : '登录工作台' }}</button>
    </form>
  </div>
</template>

<style scoped>
.login-page {
  min-height: 100vh;
  min-height: 100dvh;
  padding: 24px;
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--bg);
}
.appearance { position: absolute; top: 20px; right: 20px; }
.card {
  width: 400px;
  max-width: 100%;
  box-shadow: var(--floating-shadow);
  padding: 38px;
  display: flex;
  flex-direction: column;
  gap: 22px;
}
.brand { font-size: 18px; font-weight: 600; display: flex; align-items: center; gap: 10px; }
.logo {
  background: var(--primary);
  color: var(--on-primary);
  border-radius: 10px;
  padding: 4px 8px;
  font-size: 13px;
  font-weight: 700;
}
.sub { font-size: 12px; margin-top: -8px; }
label { display: flex; flex-direction: column; gap: 6px; font-size: 13px; }
.err { color: var(--danger); font-size: 13px; }
</style>
