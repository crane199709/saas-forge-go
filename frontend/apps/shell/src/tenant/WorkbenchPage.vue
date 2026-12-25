<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { createShellErrorTip } from '../error-tip'
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useAccessControl, useTenantClient } from '@crane199709/sdk'
import {
  EmptyState,
  ErrorAlert,
  PageHeader,
  formatDateTime,
  useLatestRequest,
  type MenuIconName,
} from '@crane199709/ui'
import {
  createNotificationApi,
  type InboxItem,
  type InboxTab,
} from './notification/notification-api'

const { t } = useI18n()
const mapError = createShellErrorTip(t)
const client = useTenantClient()
const api = createNotificationApi(client)
const access = useAccessControl()
const session = ref(client.session())
const definitions: {
  kind: InboxTab
  permission: string
  title: string
  empty: string
  icon: MenuIconName
  action: string
}[] = [
  {
    kind: 'todos',
    permission: 'todo:read',
    title: '我的待办',
    empty: '暂无待办',
    icon: 'tickets',
    action: '查看全部待办',
  },
  {
    kind: 'notifications',
    permission: 'notification:read',
    title: '未读通知',
    empty: '暂无未读通知',
    icon: 'bell',
    action: '查看全部通知',
  },
  {
    kind: 'announcements',
    permission: 'announcement:read',
    title: '最新公告',
    empty: '暂无公告',
    icon: 'guide',
    action: '查看全部公告',
  },
]

interface CardData {
  items: InboxItem[]
  count: number | null
}

const cardRequests = definitions.map((definition) => ({
  ...definition,
  req: useLatestRequest<CardData>({ mapError }),
}))

const visibleCards = computed(() =>
  cardRequests
    .filter((entry) => access.has(entry.permission))
    .map((entry) => ({
      ...entry,
      items: entry.req.data.value?.items ?? [],
      count: entry.req.data.value?.count ?? null,
      loading: entry.req.loading.value,
      error: entry.req.error.value,
    })),
)
const busy = computed(() => visibleCards.value.some((card) => card.loading))
let currentRefresh = { cancelled: false }

async function unreadNotifications(token: { cancelled: boolean }) {
  const items: InboxItem[] = []
  let number = 1
  while (items.length < 5 && !token.cancelled) {
    const result = await api.notifications(number)
    if (token.cancelled) return []
    items.push(...result.items.filter((item) => !item.read))
    if (number >= result.page.totalPages) break
    number += 1
  }
  return items.slice(0, 5)
}

function loadCard(entry: (typeof cardRequests)[number], token: { cancelled: boolean }) {
  return entry.req.run(async (): Promise<CardData> => {
    if (entry.kind === 'todos')
      return { items: (await api.todos(1, 5)).items.slice(0, 5), count: null }
    if (entry.kind === 'announcements')
      return { items: (await api.announcements()).slice(0, 3), count: null }
    const [items, unread] = await Promise.all([unreadNotifications(token), api.unreadCount()])
    return { items, count: unread.count }
  })
}

function refresh() {
  currentRefresh.cancelled = true
  const token = { cancelled: false }
  currentRefresh = token
  for (const entry of cardRequests) {
    entry.req.cancel()
    entry.req.data.value = null
    entry.req.clearError()
  }
  if (session.value) {
    for (const entry of cardRequests) {
      if (access.has(entry.permission)) void loadCard(entry, token)
    }
  }
}
function target(kind: InboxTab, item: InboxItem) {
  if (kind === 'notifications') return '/notifications'
  if (kind === 'announcements')
    return { path: '/notifications', query: { tab: kind, item: item.id } }
  const link =
    item.link ?? (item.subApp && item.route ? { appCode: item.subApp, route: item.route } : null)
  return link ? `/apps/${link.appCode}${link.route}` : null
}
onMounted(refresh)
const unsubscribe = client.onSessionChange((value) => {
  const changed =
    session.value?.membershipId !== value?.membershipId ||
    session.value?.tenantId !== value?.tenantId
  session.value = value
  if (changed) refresh()
})
onUnmounted(() => {
  currentRefresh.cancelled = true
  unsubscribe()
})
</script>

<template>
  <section class="workbench" aria-label="工作台">
    <PageHeader title="工作台">
      <template #actions>
        <el-button
          v-if="visibleCards.length"
          :disabled="busy"
          data-testid="workbench-refresh"
          @click="refresh"
          >刷新工作台</el-button
        >
      </template>
    </PageHeader>
    <p v-if="session" class="greeting" data-testid="workbench-greeting">
      {{ session.identityName }} · {{ session.tenantName }}
    </p>
    <div class="workbench-cards">
      <section
        v-for="card in visibleCards"
        :key="card.kind"
        class="workbench-card"
        :aria-label="card.title"
        :data-testid="`workbench-${card.kind}`"
      >
        <header class="card-header">
          <h3>{{ card.title }}</h3>
          <el-tag
            v-if="card.kind === 'notifications' && card.count !== null"
            :aria-label="`${card.count} 条未读通知`"
            size="small"
            >{{ card.count }}</el-tag
          >
        </header>
        <p v-if="card.loading" class="placeholder" role="status">加载中…</p>
        <ErrorAlert v-else-if="card.error" :tip="card.error" />
        <EmptyState v-else-if="!card.items.length" :icon="card.icon" :title="card.empty">
          <router-link
            class="empty-action"
            :to="{ path: '/notifications', query: { tab: card.kind } }"
            >{{ card.action }}</router-link
          >
        </EmptyState>
        <ul v-else class="workbench-list">
          <li v-for="item in card.items" :key="item.id" class="workbench-item">
            <router-link
              v-if="target(card.kind, item)"
              class="workbench-item-title"
              :to="target(card.kind, item)!"
              >{{ item.title }}</router-link
            >
            <span v-else class="workbench-item-title">{{ item.title }}</span>
            <p class="item-body">{{ item.body }}</p>
            <time>{{ formatDateTime(item.occurredAt ?? item.publishedAt) }}</time>
          </li>
        </ul>
      </section>
    </div>
  </section>
</template>

<style scoped>
.greeting {
  margin: 0 0 var(--forge-space-4);
  color: var(--el-text-color-regular);
  overflow-wrap: anywhere;
}
.workbench-cards {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: var(--forge-space-4);
  align-items: start;
}
.workbench-card {
  min-width: 0;
  padding: var(--forge-space-4);
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--forge-radius-lg);
}
.card-header {
  display: flex;
  align-items: center;
  gap: var(--forge-space-2);
  margin-bottom: var(--forge-space-3);
}
h3 {
  margin: 0;
  color: var(--el-text-color-primary);
  font-size: var(--forge-font-size-md);
  font-weight: 600;
}
.placeholder {
  margin: 0;
  padding: var(--forge-space-5) 0;
  color: var(--el-text-color-secondary);
  text-align: center;
}
.empty-action {
  color: var(--el-color-primary);
  text-decoration: none;
}
.empty-action:hover {
  text-decoration: underline;
}
.workbench-list {
  margin: 0;
  padding: 0;
  list-style: none;
}
.workbench-item {
  padding: var(--forge-space-3) 0;
  border-top: 1px solid var(--el-border-color-lighter);
}
.workbench-item-title {
  display: block;
  overflow: hidden;
  color: var(--el-text-color-primary);
  font-size: var(--forge-font-size-sm);
  text-decoration: none;
  text-overflow: ellipsis;
  white-space: nowrap;
}
a.workbench-item-title:hover {
  color: var(--el-color-primary);
}
.item-body {
  margin: var(--forge-space-1) 0;
  overflow: hidden;
  color: var(--el-text-color-secondary);
  font-size: var(--forge-font-size-sm);
  text-overflow: ellipsis;
  white-space: nowrap;
}
time {
  color: var(--el-text-color-secondary);
  font-size: var(--forge-font-size-xs);
}
@media (max-width: 900px) {
  .workbench-cards {
    grid-template-columns: 1fr;
  }
}
@media (max-width: 640px) {
  :deep(.page-header) {
    flex-direction: column;
    gap: var(--forge-space-2) !important;
  }
}
</style>
