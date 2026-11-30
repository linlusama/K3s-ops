import { createRouter, createWebHistory } from 'vue-router'
import { useAuthStore } from '../stores/auth'
import { getToken, HttpError } from '../api/http'
import {canAccessPage,legacyNacosLocation} from '../utils/configurationCenter'

// 11 项一级导航（设计文档 §3.1）；操作中心/设置为阶段2占位。
const routes = [
  { path: '/', redirect: '/overview' },
  { path: '/login', component: () => import('../views/LoginView.vue'), meta: { public: true } },
  { path: '/overview', component: () => import('../views/OverviewView.vue') },
  { path: '/environments', component: () => import('../views/EnvironmentsView.vue') },
  { path: '/namespaces', component: () => import('../views/NamespacesView.vue') },
  { path: '/applications', component: () => import('../views/ApplicationsView.vue') },
  { path: '/workloads', component: () => import('../views/WorkloadsView.vue') },
  { path: '/nodes', component: () => import('../views/NodesView.vue') },
  { path: '/entries', component: () => import('../views/ResourceEntriesView.vue') },
  { path: '/ingresses', component: () => import('../views/IngressesView.vue') },
  { path: '/network', component: () => import('../views/NetworkView.vue') },
  { path: '/storage', component: () => import('../views/StorageView.vue') },
  { path: '/config', component: () => import('../views/ConfigView.vue') },
  { path: '/nacos', redirect: (to: {query:Record<string,unknown>}) => legacyNacosLocation(to.query) },
  { path: '/observability', component: () => import('../views/ObservabilityView.vue') },
  { path: '/operations', component: () => import('../views/OperationsView.vue') },
  { path: '/settings', component: () => import('../views/SettingsView.vue') },
  { path: '/mcp', component: () => import('../views/MCPView.vue') },
  { path: '/access', component: () => import('../views/AccessView.vue') },
  { path: '/forbidden', component: () => import('../views/ForbiddenView.vue') },
  { path: '/:pathMatch(.*)*', redirect: '/' },
  { path: '/search', component: () => import('../views/SearchView.vue') },
]

export const router = createRouter({
  history: createWebHistory(),
  routes,
})

router.beforeEach(async (to) => {
  if (to.meta.public) return true
  if (!getToken()) {
    return { path: '/login', query: { redirect: to.fullPath } }
  }
  const auth=useAuthStore()
  try{await auth.restore(true)}catch(e){
    if(e instanceof HttpError&&e.code===401)return {path:'/login',query:{redirect:to.fullPath}}
    // Backend restarts and network outages retain the route and token. The
    // shell retries identity restoration before evaluating new permissions.
    return true
  }
  if(to.path==='/forbidden'&&auth.landing()!=='/forbidden')return auth.landing()
  if(to.path!=='/forbidden'&&!canAccessPage(to.path,auth.permissions))return auth.landing()
  return true
})
