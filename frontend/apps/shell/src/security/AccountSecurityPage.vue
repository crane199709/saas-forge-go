<script setup lang="ts">
import { computed, defineAsyncComponent, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ApiError } from '@crane199709/sdk'
import { ErrorAlert, PageHeader, RecoveryCodeList, useAsyncAction } from '@crane199709/ui'
import { createShellErrorTip } from '../error-tip'
import { usePlatformClient, useShellRealm, useTenantShellClient } from '../shell'
import { createAccountSecurityApi } from './account-security-api'
import MfaBindForm from './MfaBindForm.vue'

const LeaveTenantSection = defineAsyncComponent(
  () => import('../tenant/security/LeaveTenantSection.vue'),
)

const realm = useShellRealm()
const isPlatform = realm === 'platform'

const { t } = useI18n()
const mapError = createShellErrorTip(t)
const platformApi = isPlatform ? createAccountSecurityApi(usePlatformClient()) : null
const tenantClient = isPlatform ? null : useTenantShellClient()

const session = ref(tenantClient ? tenantClient.session() : null)
if (tenantClient) {
  const unsubscribe = tenantClient.onSessionChange((value) => {
    session.value = value
  })
  onUnmounted(unsubscribe)
}

const identityId = computed(() => {
  // IAM 签发的当前 Access Token 以 sub 标识 Identity；这里只展示，不据此判断权限。
  const payload = session.value?.accessToken.split('.')[1]
  if (!payload) return null
  try {
    const { sub } = JSON.parse(atob(payload.replace(/-/g, '+').replace(/_/g, '/')))
    return typeof sub === 'string' && sub ? sub : null
  } catch {
    return null
  }
})

const action = useAsyncAction({ mapError })
const error = action.error
const busy = action.busy

const currentPassword = ref('')
const newPassword = ref('')
const passwordChanged = ref(false)

// Platform 端更换验证器步骤：起点 → 已绑定时验证旧动态码 → 扫码确认。
const step = ref<'idle' | 'verify' | 'bind'>('idle')
const replaceCode = ref('')
const otpauthUri = ref('')
const mfaUpdated = ref(false)
const regenerateCode = ref('')

// Tenant 端验证器状态
const bound = ref<boolean | null>(null)
const binding = ref(false)
const manageCode = ref('')

const recoveryCodes = ref<string[] | null>(null)

const hasCode = (cause: unknown, code: string) => cause instanceof ApiError && cause.code === code

function showError(cause: unknown) {
  error.value = mapError(cause)
}

const loadTenantStatus = () =>
  action.run(async () => {
    bound.value = (await tenantClient!.mfaStatus()).bound
  })

if (!isPlatform) {
  onMounted(() => void loadTenantStatus())
}

function changePassword() {
  passwordChanged.value = false
  return action.run(async () => {
    if (isPlatform) {
      await platformApi!.changePassword(currentPassword.value, newPassword.value)
    } else {
      await tenantClient!.changePassword(currentPassword.value, newPassword.value)
    }
    currentPassword.value = ''
    newPassword.value = ''
    passwordChanged.value = true
  })
}

// Platform 接口不提供绑定状态查询，先尝试开始绑定：未绑定（如被重置后）直接扫码，已绑定时才需要旧动态码。
function startChange() {
  mfaUpdated.value = false
  return action.run(async () => {
    try {
      otpauthUri.value = (await platformApi!.startBinding()).otpauthUri
      step.value = 'bind'
    } catch (cause) {
      if (!hasCode(cause, 'mfa.alreadyBound')) throw cause
      step.value = 'verify'
    }
  })
}

function startReplacement() {
  return action.run(async () => {
    otpauthUri.value = (await platformApi!.startReplacement(replaceCode.value.trim())).otpauthUri
    replaceCode.value = ''
    step.value = 'bind'
  })
}

function bindFailed(cause: unknown) {
  showError(cause)
  // 进行中的绑定已失效，这张二维码不能再用。
  if (hasCode(cause, 'mfa.bindingExpired')) step.value = 'idle'
}

function platformBound() {
  step.value = 'idle'
  mfaUpdated.value = true
}

function cancelChange() {
  step.value = 'idle'
  replaceCode.value = ''
  error.value = null
}

function regeneratePlatform() {
  return action.run(async () => {
    recoveryCodes.value = (
      await platformApi!.regenerateRecoveryCodes(regenerateCode.value.trim())
    ).recoveryCodes
    regenerateCode.value = ''
  })
}

function tenantBindDone() {
  binding.value = false
  return loadTenantStatus()
}

function regenerateTenant() {
  return action.run(async () => {
    recoveryCodes.value = (
      await tenantClient!.regenerateRecoveryCodes(manageCode.value.trim())
    ).recoveryCodes
    manageCode.value = ''
  })
}

function unbindTenant() {
  return action.run(async () => {
    await tenantClient!.unbindMfa(manageCode.value.trim())
    manageCode.value = ''
    bound.value = (await tenantClient!.mfaStatus()).bound
  })
}
</script>

<template>
  <section class="account-security" :aria-label="t('account.title')">
    <PageHeader :title="t('account.title')" />
    <ErrorAlert v-if="error" :tip="error" />

    <section class="block">
      <h3>{{ t('account.password.title') }}</h3>
      <el-alert
        v-if="passwordChanged"
        type="success"
        :closable="false"
        :title="t('account.password.done')"
      />
      <el-form label-position="top" data-testid="password-form" @submit.prevent="changePassword">
        <el-form-item :label="t('account.password.current')" for="current-password">
          <el-input
            id="current-password"
            v-model="currentPassword"
            name="current-password"
            type="password"
            autocomplete="current-password"
            required
            show-password
          />
        </el-form-item>
        <el-form-item :label="t('account.password.new')" for="new-password">
          <el-input
            id="new-password"
            v-model="newPassword"
            name="new-password"
            type="password"
            autocomplete="new-password"
            required
            show-password
          />
        </el-form-item>
        <el-button native-type="submit" type="primary" :loading="busy">{{
          t('account.password.submit')
        }}</el-button>
      </el-form>
    </section>

    <template v-if="isPlatform">
      <section class="block" data-testid="mfa-section">
        <h3>{{ t('account.mfa.title') }}</h3>
        <template v-if="step === 'bind'">
          <MfaBindForm
            :otpauth-uri="otpauthUri"
            :confirm="platformApi!.confirmBinding"
            @bound="platformBound"
            @submitting="error = null"
            @error="bindFailed"
          />
          <el-button link @click="cancelChange">{{ t('account.mfa.cancel') }}</el-button>
        </template>
        <el-form
          v-else-if="step === 'verify'"
          label-position="top"
          data-testid="replace-form"
          @submit.prevent="startReplacement"
        >
          <p>{{ t('account.mfa.verifyHint') }}</p>
          <el-form-item :label="t('account.mfa.code')" for="replace-code">
            <el-input
              id="replace-code"
              v-model="replaceCode"
              name="replace-code"
              autocomplete="one-time-code"
              inputmode="numeric"
              maxlength="6"
              required
            />
          </el-form-item>
          <el-button native-type="submit" type="primary" :loading="busy">{{
            t('account.mfa.next')
          }}</el-button>
          <el-button link @click="cancelChange">{{ t('account.mfa.cancel') }}</el-button>
        </el-form>
        <template v-else>
          <el-alert
            v-if="mfaUpdated"
            type="success"
            :closable="false"
            :title="t('account.mfa.updated')"
          />
          <p>{{ t('account.mfa.changeHint') }}</p>
          <el-button data-testid="mfa-change" :loading="busy" @click="startChange">{{
            t('account.mfa.change')
          }}</el-button>
        </template>
      </section>

      <section class="block">
        <h3>{{ t('account.recovery.title') }}</h3>
        <RecoveryCodeList
          v-if="recoveryCodes"
          :codes="recoveryCodes"
          @done="recoveryCodes = null"
        />
        <el-form
          v-else
          label-position="top"
          data-testid="regenerate-form"
          @submit.prevent="regeneratePlatform"
        >
          <p>{{ t('account.recovery.hint') }}</p>
          <el-form-item :label="t('account.mfa.code')" for="regenerate-code">
            <el-input
              id="regenerate-code"
              v-model="regenerateCode"
              name="regenerate-code"
              autocomplete="one-time-code"
              inputmode="numeric"
              maxlength="6"
              required
            />
          </el-form-item>
          <el-button native-type="submit" :loading="busy">{{
            t('account.recovery.submit')
          }}</el-button>
        </el-form>
      </section>
    </template>

    <template v-else>
      <section class="block" data-testid="mfa-section">
        <h3>{{ t('account.mfa.title') }}</h3>
        <RecoveryCodeList
          v-if="recoveryCodes"
          :codes="recoveryCodes"
          @done="recoveryCodes = null"
        />
        <MfaBindForm
          v-else-if="binding"
          @bound="tenantBindDone"
          @submitting="error = null"
          @error="showError"
        />
        <template v-else-if="bound === false">
          <p>{{ t('account.mfa.unbound') }}</p>
          <el-button type="primary" data-testid="mfa-bind" @click="binding = true">{{
            t('account.mfa.bind')
          }}</el-button>
        </template>
        <template v-else-if="bound">
          <p>{{ t('account.mfa.bound') }}</p>
          <el-form label-position="top" @submit.prevent>
            <el-form-item :label="t('account.mfa.code')" for="mfa-manage-code">
              <el-input
                id="mfa-manage-code"
                v-model="manageCode"
                name="mfa-manage-code"
                autocomplete="one-time-code"
                inputmode="numeric"
                maxlength="6"
              />
            </el-form-item>
          </el-form>
          <p class="hint">
            {{ t('account.mfa.regenerateHint') }} {{ t('account.mfa.unbindHint') }}
          </p>
          <el-button
            data-testid="mfa-regenerate"
            :loading="busy"
            :disabled="!manageCode"
            @click="regenerateTenant"
            >{{ t('account.mfa.regenerate') }}</el-button
          >
          <el-button
            type="danger"
            data-testid="mfa-unbind"
            :loading="busy"
            :disabled="!manageCode"
            @click="unbindTenant"
            >{{ t('account.mfa.unbind') }}</el-button
          >
        </template>
      </section>

      <section
        v-if="session"
        class="block current-session"
        :aria-label="t('account.session.title')"
      >
        <h3>{{ t('account.session.title') }}</h3>
        <el-descriptions :column="1" border>
          <el-descriptions-item :label="t('account.session.identityName')">
            {{ session.identityName || '—' }}
          </el-descriptions-item>
          <el-descriptions-item :label="t('account.session.tenantName')">
            {{ session.tenantName || '—' }}
          </el-descriptions-item>
          <el-descriptions-item :label="t('account.session.identityId')">
            {{ identityId || '—' }}
          </el-descriptions-item>
          <el-descriptions-item :label="t('account.session.tenantId')">
            {{ session.tenantId || '—' }}
          </el-descriptions-item>
          <el-descriptions-item :label="t('account.session.membershipId')">
            {{ session.membershipId || '—' }}
          </el-descriptions-item>
        </el-descriptions>
      </section>

      <LeaveTenantSection class="block" />
    </template>
  </section>
</template>

<style scoped>
.account-security {
  display: flex;
  flex-direction: column;
  gap: var(--forge-space-4);
  max-width: 640px;
}
.block + .block {
  padding-top: var(--forge-space-4);
  border-top: 1px solid var(--el-border-color-lighter);
}
h3 {
  margin: 0 0 var(--forge-space-3);
  font-size: var(--forge-font-size-md);
  font-weight: 600;
}
.current-session :deep(.el-descriptions__table) {
  table-layout: fixed;
}
.current-session :deep(.el-descriptions__label) {
  width: 140px;
  white-space: nowrap;
}
.current-session :deep(.el-descriptions__content) {
  overflow-wrap: anywhere;
}
.hint {
  color: var(--el-text-color-secondary);
}
</style>
