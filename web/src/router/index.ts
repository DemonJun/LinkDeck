import { createRouter, createWebHistory } from 'vue-router'

const router = createRouter({
  history: createWebHistory(),
  routes: [
    {
      path: '/',
      name: 'dashboard',
      meta: { title: '工作总览' },
      component: () => import('@/views/DashboardView.vue'),
    },
    {
      path: '/sources',
      name: 'sources',
      meta: { title: '订阅来源' },
      component: () => import('@/views/SourcesView.vue'),
    },
    {
      path: '/probes',
      name: 'probes',
      meta: { title: '节点探测' },
      component: () => import('@/views/ProbesView.vue'),
    },
    {
      path: '/relay',
      name: 'relay',
      meta: { title: '节点中继' },
      component: () => import('@/views/RelayView.vue'),
    },
    {
      path: '/publish',
      name: 'publish',
      meta: { title: '订阅发布' },
      component: () => import('@/views/PublishView.vue'),
    },
    {
      path: '/:pathMatch(.*)*',
      redirect: '/',
    },
  ],
})

export default router
