<script setup lang="ts">
import {computed} from 'vue'
import type {DeploymentSpec,DeploymentPlan} from '../../api/appdeploy'
import type {Job} from '../../api/types'
import OpsIcon from './OpsIcon.vue'
import {appType} from '../../utils/applicationBuild'
const props=defineProps<{spec?:DeploymentSpec;plan?:DeploymentPlan;job?:Job}>()
const active=computed(()=>props.spec?.source==='git'||props.job?.params?.source==='git')
const rows=computed(()=>{
 const values=props.job?.params
 if(values)return [{name:'代码仓库',value:values.gitUrl},{name:'代码分支',value:values.gitBranch},{name:'Git 提交',value:values.sourceCommit},{name:'生成版本',value:values.imageTag},{name:'部署镜像',value:values.image}].filter(r=>r.value)
 return [{name:'应用类型',value:props.spec&&appType(props.spec)==='frontend'?'前端应用':'后端服务'},{name:'代码仓库',value:props.spec?.gitUrl},{name:'代码分支',value:props.spec?.gitBranch},...(props.spec?.buildTemplate==='node'&&props.spec.frontend?[{name:'Node / 包管理器',value:'Node '+props.spec.frontend.nodeVersion+' · '+props.spec.frontend.packageManager},{name:'前端构建命令',value:props.spec.frontend.buildCommand},{name:'静态产物目录',value:props.spec.frontend.outputDir}]:[]),{name:'生成镜像',value:props.plan?.imageRepository}]
})
</script>
<template><section v-if="active" class="build-info" aria-label="Git 构建信息"><div v-if="!job" class="build-flow"><span>Git 检出</span><OpsIcon name="right" :size="13"/><span>构建镜像</span><OpsIcon name="right" :size="13"/><span>Harbor</span><OpsIcon name="right" :size="13"/><span>部署与验证</span></div><h3 v-else>源码与镜像记录</h3><dl><template v-for="r in rows" :key="r.name"><dt>{{r.name}}</dt><dd class="mono">{{r.value}}</dd></template></dl><p v-if="!job">版本自动包含构建号、命名空间、时间和提交号。仓库、分支与构建文件会在 Jenkins 检出阶段验证，无需填写预先存在的镜像。</p><p v-else-if="!job.params?.imageTag">Jenkins 构建后将同步实际提交、镜像标签和部署摘要。</p></section></template>
<style scoped>
.build-info{padding:19px;border:1px solid var(--border);border-radius:11px;background:var(--bg);margin:20px 0}.build-flow{display:flex;align-items:center;gap:8px;flex-wrap:wrap;font-size:12px;font-weight:600}.build-info h3{font-size:13px;margin:0}.build-info dl{display:grid;grid-template-columns:auto minmax(0,1fr);gap:11px 16px;font-size:12px;margin:18px 0 0;line-height:1.8}.build-info dt{color:var(--text-2)}.build-info dd{margin:0;overflow-wrap:anywhere}.build-info>p{font-size:11px;color:var(--text-2);line-height:1.9;margin:15px 0 0}
</style>
