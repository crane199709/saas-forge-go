<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import type { PlatformSession, TenantSession } from '@crane199709/sdk'
import { signOut } from './login-flow'
import { usePlatformClient, useShellRealm, useTenantShellClient } from './shell'

const realm = useShellRealm()
const { t } = useI18n()
const router = useRouter()
const client = realm === 'platform' ? usePlatformClient() : useTenantShellClient()
const session = ref<PlatformSession | TenantSession | null>(client.session())
onUnmounted(
  client.onSessionChange((value) => {
    session.value = value
  }),
)

const displayName = computed(() => {
  if (!session.value) return ''
  return 'operatorName' in session.value ? session.value.operatorName : session.value.identityName
})

// 会话清除后路由守卫离开当前页面回到登录页，IAM 退出失败由登录页提示。
function command(name: string) {
  if (name === 'logout') void signOut(client)
  else if (name === 'accountSecurity') void router.push('/account/security')
}
</script>

<template>
  <el-dropdown v-if="session" trigger="click" @command="command">
    <el-button link data-testid="user-menu">{{ displayName }}</el-button>
    <template #dropdown>
      <el-dropdown-menu>
        <el-dropdown-item command="accountSecurity" data-testid="user-account-security">{{
          t(realm === 'platform' ? 'account.title' : 'account.nav')
        }}</el-dropdown-item>
        <el-dropdown-item command="logout" data-testid="user-logout">{{
          t('auth.logout')
        }}</el-dropdown-item>
      </el-dropdown-menu>
    </template>
  </el-dropdown>
</template>
