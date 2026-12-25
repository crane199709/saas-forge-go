<script setup lang="ts">
import { computed, inject, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { tenantClientKey } from '@crane199709/sdk'
import { ErrorAlert, PageHeader, useLatestRequest } from '@crane199709/ui'
import { createShellErrorTip } from '../../error-tip'
import RoleListPanel from './RoleListPanel.vue'
import RoleMemberPanel from './RoleMemberPanel.vue'
import {
  createRoleApi,
  type ConditionOptions,
  type DataResource,
  type PermissionTree,
  type Role,
} from './role-api'

const { t } = useI18n()
const client = inject(tenantClientKey)
if (!client) throw new Error('Shell must provide a TenantClient')
const api = createRoleApi(client)
const tab = ref('roles')

interface RolePageData {
  roles: Role[]
  permissionTree: PermissionTree
  dataResources: DataResource[]
  conditionOptions: ConditionOptions
}

const emptyTree: PermissionTree = { menus: [], others: [] }
const emptyOptions: ConditionOptions = {
  subject: [],
  environment: [],
  departments: [],
  positions: [],
}

const loadReq = useLatestRequest<RolePageData>({ mapError: createShellErrorTip(t) })
const roles = computed(() => loadReq.data.value?.roles ?? [])
const permissionTree = computed(() => loadReq.data.value?.permissionTree ?? emptyTree)
const dataResources = computed(() => loadReq.data.value?.dataResources ?? [])
const conditionOptions = computed(() => loadReq.data.value?.conditionOptions ?? emptyOptions)
const loaded = computed(() => loadReq.data.value !== null)
const error = loadReq.error

// 成员分配要展示角色名称，角色、可授予的权限码、数据资源与条件编辑选项在页面级统一加载。
function load() {
  return loadReq.run(async () => {
    const [roleList, tree, resources, options] = await Promise.all([
      api.roles(),
      api.permissionTree(),
      api.dataResources(),
      api.conditionOptions(),
    ])
    return {
      roles: roleList,
      permissionTree: tree,
      dataResources: resources,
      conditionOptions: options,
    }
  })
}

onMounted(() => void load())
</script>

<template>
  <section>
    <PageHeader :title="t('role.title')" />
    <ErrorAlert v-if="error" :tip="error" />
    <el-tabs v-if="loaded" v-model="tab">
      <el-tab-pane :label="t('role.tabs.roles')" name="roles">
        <RoleListPanel
          :api="api"
          :roles="roles"
          :permission-tree="permissionTree"
          :data-resources="dataResources"
          :condition-options="conditionOptions"
          @changed="load"
        />
      </el-tab-pane>
      <el-tab-pane :label="t('role.tabs.members')" name="members" lazy>
        <RoleMemberPanel :api="api" :roles="roles" @changed="load" />
      </el-tab-pane>
    </el-tabs>
  </section>
</template>
