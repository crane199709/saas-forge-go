<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ApiError } from '@crane199709/sdk'
import {
  EmptyState,
  ErrorAlert,
  PageHeader,
  overlaySize,
  useAsyncAction,
  useLatestRequest,
} from '@crane199709/ui'
import { createShellErrorTip } from '../../error-tip'
import { usePlatformClient } from '../../shell'
import { createIdentityApi, type IdentityApi, type IdentityLookup } from './identity-api'

const props = defineProps<{ api?: IdentityApi }>()
const api = props.api ?? createIdentityApi(usePlatformClient())
const { t } = useI18n()
const mapError = createShellErrorTip(t)
const lookupReq = useLatestRequest<IdentityLookup>({ mapError })
const resetAction = useAsyncAction({ mapError })
const identifier = ref('')
const identity = lookupReq.data
const busy = computed(() => lookupReq.loading.value || resetAction.busy.value)
const error = computed(() => lookupReq.error.value ?? resetAction.error.value)
const confirming = ref(false)
const resetDone = ref(false)

async function search() {
  resetAction.clearError()
  resetDone.value = false
  identity.value = null
  await lookupReq.run(() => api.lookup(identifier.value.trim()))
}

async function reset() {
  const target = identity.value
  if (!target) return
  lookupReq.clearError()
  const result = await resetAction.run(async () => {
    try {
      await api.resetMfa(target.identityId)
    } catch (cause) {
      // 页面展示的状态已过期：对方在此期间已解绑或被他人重置。
      if (cause instanceof ApiError && cause.code === 'mfa.notBound') {
        identity.value = { ...target, mfaBound: false }
      }
      throw cause
    }
  })
  confirming.value = false
  if (result.ok) {
    identity.value = { ...target, mfaBound: false }
    resetDone.value = true
  }
}
</script>

<template>
  <section :aria-label="t('identity.title')">
    <PageHeader :title="t('identity.title')" />
    <ErrorAlert v-if="error" class="page-error" :tip="error" />
    <el-form class="lookup" data-testid="identity-lookup" @submit.prevent="search">
      <el-input
        id="identity-identifier"
        v-model="identifier"
        name="identifier"
        maxlength="254"
        required
        :aria-label="t('identity.identifier')"
        :placeholder="t('identity.identifier')"
      />
      <el-button native-type="submit" type="primary" :loading="busy">{{
        t('identity.search')
      }}</el-button>
    </el-form>
    <EmptyState v-if="!identity && !error" icon="search" :title="t('identity.emptyHint')" />

    <el-descriptions v-if="identity" :column="1" border class="result">
      <el-descriptions-item :label="t('identity.displayName')">{{
        identity.displayName
      }}</el-descriptions-item>
      <el-descriptions-item :label="t('identity.mfa')">
        <el-tag :type="identity.mfaBound ? 'success' : 'info'" data-testid="identity-mfa-status">{{
          identity.mfaBound ? t('identity.bound') : t('identity.unbound')
        }}</el-tag>
        <el-button
          v-if="identity.mfaBound"
          link
          type="danger"
          class="reset"
          data-testid="identity-mfa-reset"
          @click="confirming = true"
          >{{ t('identity.reset') }}</el-button
        >
      </el-descriptions-item>
    </el-descriptions>
    <el-alert
      v-if="resetDone"
      class="result"
      type="success"
      :closable="false"
      :title="t('identity.resetDone')"
    />

    <el-dialog
      v-model="confirming"
      :width="overlaySize.dialogSm"
      :title="t('identity.resetTitle', { name: identity?.displayName ?? '' })"
    >
      <p>{{ t('identity.resetHint') }}</p>
      <template #footer>
        <el-button
          type="danger"
          :loading="busy"
          data-testid="identity-mfa-reset-confirm"
          @click="reset"
          >{{ t('identity.reset') }}</el-button
        >
      </template>
    </el-dialog>
  </section>
</template>

<style scoped>
.page-error {
  margin-bottom: var(--forge-space-3);
}
.lookup {
  display: flex;
  gap: var(--forge-space-2);
}
.lookup,
.result,
.page-error {
  max-width: 560px;
  margin-inline: auto;
}
.result {
  margin-top: var(--forge-space-4);
}
.reset {
  margin-left: var(--forge-space-3);
}
</style>
