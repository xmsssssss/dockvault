import { createRouter, createWebHistory } from 'vue-router'
import { getToken } from '../api/client'

import LoginView from '../views/LoginView.vue'
import AppLayout from '../views/AppLayout.vue'
import DashboardView from '../views/DashboardView.vue'
import ProjectsView from '../views/ProjectsView.vue'
import RestoreView from '../views/RestoreView.vue'
import StoragesView from '../views/StoragesView.vue'
import SettingsView from '../views/SettingsView.vue'

const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/login', name: 'login', component: LoginView },
    {
      path: '/',
      component: AppLayout,
      redirect: '/dashboard',
      children: [
        { path: 'dashboard', name: 'dashboard', component: DashboardView },
        { path: 'projects', name: 'projects', component: ProjectsView },
        { path: 'restore', name: 'restore', component: RestoreView },
        { path: 'storages', name: 'storages', component: StoragesView },
        { path: 'settings', name: 'settings', component: SettingsView }
      ]
    }
  ]
})

router.beforeEach((to) => {
  if (to.path !== '/login' && !getToken()) {
    return '/login'
  }
  return true
})

export default router
