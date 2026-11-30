<script setup lang="ts">
import {computed} from 'vue'
import type {DeploymentSpec,DeploymentBuildProfile} from '../../api/appdeploy'
import OpsSelect from './OpsSelect.vue'
import OpsIcon from './OpsIcon.vue'
import FrontendBuildFields from './FrontendBuildFields.vue'
import {appType,templatesFor} from '../../utils/applicationBuild'
const props=defineProps<{form:DeploymentSpec;profile?:DeploymentBuildProfile}>()
const repository=computed(()=>props.profile?props.profile.registryPrefix+'/'+props.form.name:'')
const templates=computed(()=>templatesFor(appType(props.form)))
</script>
<template>
 <section class="source-config" aria-label="应用来源">
  <div class="source-heading"><h3>应用来源</h3><span>新服务可以直接从 Git 开始</span></div>
  <div class="source-options">
   <button :aria-pressed="form.source==='git'" aria-label="从 Git 构建" @click="form.source='git'"><OpsIcon name="branch" :size="21"/><div><strong>从 Git 构建</strong><p>拉取代码、构建镜像、推送 Harbor 并部署</p></div><i><OpsIcon v-if="form.source==='git'" name="check" :size="13"/></i></button>
   <button :aria-pressed="form.source==='image'" aria-label="使用已有镜像" @click="form.source='image'"><OpsIcon name="box" :size="21"/><div><strong>使用已有镜像</strong><p>已有可用版本，直接配置运行与访问方式</p></div><i><OpsIcon v-if="form.source==='image'" name="check" :size="13"/></i></button>
  </div>
  <template v-if="form.source==='git'">
   <div class="source-fields">
    <label class="full-width">Git 仓库地址<input v-model.trim="form.gitUrl" class="field mono" :placeholder="(profile?.gitPrefixes?.[0]||'https://git.example.com/业务/')+'服务.git'" autocomplete="off" aria-label="Git 仓库地址"><small>填写代码仓库地址，无需预先构建镜像。使用已关联的 Jenkins 凭据，不在地址中填写密码或令牌。</small></label>
    <label>代码分支<input v-model.trim="form.gitBranch" class="field mono" placeholder="例如 main、master 或 test" aria-label="代码分支"><small>填写仓库中实际存在的分支，平台会记录检出的提交版本。</small></label>
    <div class="control"><span>构建方式</span><OpsSelect v-model="form.buildTemplate" :options="templates" label="源码构建方式"/></div>
    <label>构建目录<input v-model.trim="form.buildContext" class="field mono" placeholder="." aria-label="构建目录"><small>相对于仓库根目录，多项目仓库可填写服务子目录。</small></label>
    <label v-if="form.buildTemplate==='dockerfile'">Dockerfile 路径<input v-model.trim="form.dockerfile" class="field mono" placeholder="Dockerfile" aria-label="Dockerfile 路径"><small>相对于构建目录。没有 Dockerfile 的 Java 服务可选择 Maven 模板。</small></label>
    <label v-else-if="form.buildTemplate.startsWith('maven')"><span>Jar 产物路径 <span class="optional">选填</span></span><input v-model.trim="form.artifactPath" class="field mono" placeholder="例如 server/target/*.jar" aria-label="Jar 产物路径"><small>留空时查找唯一可执行 Jar；多模块项目建议明确指定。</small></label>
   </div>
   <FrontendBuildFields v-if="form.buildTemplate==='node'&&form.frontend" v-model="form.frontend"/>
   <div v-if="profile" class="build-destination"><OpsIcon name="box" :size="19"/><div><strong>镜像由平台自动生成</strong><code>{{repository}}</code><p>版本包含 {{form.namespace}}、构建号与 Git 提交，推送成功后按 sha256 摘要部署。</p><small>Git 目录：{{profile.gitPrefixes.join('、')}}</small></div></div>
   <p v-else class="form-error">当前业务与命名空间尚未配置源码构建连接，请调整业务或选择已有镜像。</p>
  </template>
  <label v-else class="image-source">容器镜像<input v-model.trim="form.image" class="field mono" placeholder="registry.example.com/team/app:v1" autocomplete="off" aria-label="容器镜像"><small>填写带版本或 sha256 摘要的完整地址，镜像拉取凭据在下方配置。</small></label>
 </section>
</template>
<style scoped>
.source-heading{display:flex;align-items:center;justify-content:space-between;gap:12px}.source-heading h3{font-size:14px;margin:0}.source-heading>span{font-size:11px;color:var(--text-2)}.source-options{display:grid;grid-template-columns:1fr 1fr;gap:12px;margin-top:16px}.source-options button{display:flex;align-items:center;gap:12px;text-align:left;padding:19px;border:1px solid var(--control-border);border-radius:11px;background:var(--panel);color:var(--text-1);transition:border-color 160ms,background 160ms}.source-options button[aria-pressed=true]{border-color:var(--primary);background:var(--bg)}.source-options button>svg{flex-shrink:0}.source-options button>div{flex:1}.source-options strong{font-size:13px}.source-options p{font-size:11px;color:var(--text-2);line-height:1.8;margin:7px 0 0}.source-options i{width:18px;height:18px;border:1px solid var(--control-border);border-radius:50%;display:grid;place-items:center;flex-shrink:0}.source-options button[aria-pressed=true] i{background:var(--primary);border-color:var(--primary);color:var(--on-primary)}.source-fields{display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1fr);gap:23px 22px;margin-top:24px}.source-fields label,.control,.image-source{display:flex;flex-direction:column;gap:10px;font-size:13px;min-width:0}.source-fields .full-width{grid-column:1/-1}.source-fields small,.image-source small{font-size:11px;line-height:1.8;color:var(--text-2)}.optional{font-size:10px;color:var(--text-2);margin-top:-6px}.image-source{margin-top:24px}.build-destination{display:flex;gap:12px;border:1px solid var(--border);border-radius:10px;background:var(--bg);padding:17px;margin-top:22px;color:var(--text-2)}.build-destination>div{min-width:0}.build-destination strong{font-size:12px;color:var(--text-1)}.build-destination code{display:block;overflow-wrap:anywhere;color:var(--text-1);font-size:12px;margin-top:8px}.build-destination p,.build-destination small{display:block;font-size:11px;line-height:1.8;margin:7px 0 0;overflow-wrap:anywhere}.build-destination svg{flex-shrink:0}.form-error{margin:18px 0 0}@media(max-width:700px){.source-options,.source-fields{grid-template-columns:1fr}.source-heading{align-items:flex-start;flex-direction:column;gap:6px}.source-options button{padding:16px}.source-fields{gap:21px}}
</style>
