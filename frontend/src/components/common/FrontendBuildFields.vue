<script setup lang="ts">
import {watch} from 'vue'
import type {FrontendBuildSettings} from '../../api/appdeploy'
import {packageBuildCommand} from '../../utils/applicationBuild'
import OpsSelect from './OpsSelect.vue'
const form=defineModel<FrontendBuildSettings>({required:true})
watch(()=>form.value.packageManager,(value,old)=>{if(form.value.buildCommand===packageBuildCommand(old))form.value.buildCommand=packageBuildCommand(value)})
</script>
<template>
 <section class="frontend-build" aria-label="前端构建配置">
  <div class="frontend-heading"><h4>前端构建</h4><span>源码 → 静态资源 → Nginx 镜像</span></div>
  <div class="frontend-grid">
   <label><span>Node.js 版本</span><input v-model.trim="form.nodeVersion" class="field mono" aria-label="前端 Node 版本" list="frontend-node-versions" maxlength="32" placeholder="例如 node18、22 或 18.20.8"><datalist id="frontend-node-versions"><option v-for="v in ['24','22','20','18','16','14']" :key="v" :value="v"/></datalist><small>构建节点已有版本直接复用，缺少时自动下载。每次发布还可以单独选择版本。</small></label>
   <div class="control"><span>包管理器</span><OpsSelect v-model="form.packageManager" label="前端包管理器" :options="[{value:'npm',label:'npm'},{value:'pnpm',label:'pnpm'},{value:'yarn',label:'Yarn'}]"/></div>
   <label class="full"><span>构建命令</span><textarea v-model="form.buildCommand" class="field mono" rows="2" maxlength="4000" aria-label="前端构建命令" placeholder="例如 npm run build -- --mode dev" spellcheck="false"/><small>沿用 FRONTEND_BUILD_COMMAND，可填写项目已有脚本和环境参数。命令在 Node 容器的构建目录执行。</small></label>
   <label class="full"><span>静态产物目录</span><input v-model.trim="form.outputDir" class="field mono" aria-label="前端产物目录" placeholder="dist"><small>相对于构建目录，例如 dist、build、dist/build/h5；必须包含 index.html。Nuxt / SSR 项目选择仓库 Dockerfile。</small></label>
  </div>
  <details :open="!!form.installCommand||!!form.nginxConfig" class="advanced-build"><summary>依赖安装与 Nginx 配置<span>选填</span></summary><div class="frontend-grid">
   <label class="full"><span>自定义依赖安装命令</span><textarea v-model="form.installCommand" class="field mono" rows="2" maxlength="4000" aria-label="前端依赖安装命令" placeholder="留空按所选包管理器和锁文件安装，例如 npm ci" spellcheck="false"/><small>需要兼容旧依赖时可填写 npm install --legacy-peer-deps，或项目要求的安装步骤。</small></label>
   <label class="full"><span>Nginx 配置路径</span><input v-model.trim="form.nginxConfig" class="field mono" aria-label="前端 Nginx 配置路径" placeholder="例如 deploy/nginx.conf"><small>相对于构建目录的 server 配置文件，可配置 API 代理；需监听所填容器端口。留空自动生成支持前端路由的配置。</small></label>
  </div></details>
  <p class="frontend-note">开发、测试环境使用对应构建脚本或 --mode 参数。下方环境变量属于容器运行配置，不会自动写入静态资源。</p>
 </section>
</template>
<style scoped>
.frontend-build{margin-top:22px;border:1px solid var(--border);border-radius:11px;background:var(--panel);padding:20px;min-width:0}.frontend-heading{display:flex;justify-content:space-between;gap:10px;align-items:center;margin-bottom:20px}.frontend-heading h4{font-size:13px;margin:0}.frontend-heading>span{font-size:11px;color:var(--text-2)}.frontend-grid{display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1fr);gap:20px}.frontend-grid label,.control{display:flex;flex-direction:column;gap:9px;font-size:13px;min-width:0}.full{grid-column:1/-1}.field{width:100%;box-sizing:border-box}.mono{font-family:ui-monospace,SFMono-Regular,monospace;font-size:12px;line-height:1.7}small,.frontend-note{font-size:11px;color:var(--text-2);line-height:1.8}.advanced-build{border-top:1px solid var(--border);margin-top:22px;padding-top:16px}.advanced-build summary{cursor:pointer;font-size:12px;font-weight:600}.advanced-build summary span{margin-left:8px;color:var(--text-2);font-size:11px;font-weight:400}.advanced-build .frontend-grid{margin-top:20px}.frontend-note{margin:18px 0 0}@media(max-width:700px){.frontend-build{padding:16px}.frontend-grid{grid-template-columns:1fr}.frontend-heading{align-items:flex-start;flex-direction:column}}
</style>
