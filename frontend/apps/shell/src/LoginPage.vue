<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import {
  ApiError,
  type MfaFactor,
  type PlatformLoginResult,
  type TenantLoginResult,
} from '@crane199709/sdk'
import { ErrorAlert, MfaLoginForm } from '@crane199709/ui'
import AuthCard from './AuthCard.vue'
import { errorTip, type ErrorTip } from './error-tip'
import { loginFlow, safeRedirect, signOut } from './login-flow'
import MfaBindForm from './security/MfaBindForm.vue'
import { usePlatformClient, useShellRealm, useTenantShellClient } from './shell'
import RegisterForm from './tenant/RegisterForm.vue'
import SendCodeButton from './tenant/SendCodeButton.vue'

const realm = useShellRealm()
const isPlatform = realm === 'platform'
const fieldPrefix = isPlatform ? 'operator' : 'tenant'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const platformClient = isPlatform ? usePlatformClient() : null
const tenantClient = isPlatform ? null : useTenantShellClient()

const account = ref('')
const password = ref('')
// Tenant 端未登录时的入口：账号密码、邮箱或手机验证码、自主注册；Platform 端仅支持账号密码。
const mode = ref<'password' | 'code' | 'register'>('password')
const target = ref('')
const code = ref('')
const busy = ref(false)
// First Factor 通过后的步骤：已绑定验证器时输入动态码；强制 MFA 且未绑定时当场绑定。
const step = ref<'credentials' | 'mfa' | 'bind'>('credentials')
const otpauthUri = ref('')
let bindMembershipId = ''
const error = ref<ErrorTip | null>(isPlatform ? null : loginFlow.error)
if (!isPlatform) loginFlow.error = null

function isSessionLost(cause: unknown) {
  if (cause instanceof ApiError) return ['auth.mfaExpired', 'auth.failed'].includes(cause.code)
  return cause instanceof Error && cause.message === 'auth.failed'
}

function showError(cause: unknown) {
  error.value = errorTip(cause, t)
  if (isPlatform && isSessionLost(cause)) step.value = 'credentials'
}

function clearError() {
  error.value = null
  loginFlow.logoutFailed = false
}

function backToCredentials() {
  step.value = 'credentials'
  clearError()
}

function switchMode(next: typeof mode.value) {
  mode.value = next
  clearError()
}

async function enterPlatform(authenticate: () => Promise<PlatformLoginResult>) {
  busy.value = true
  clearError()
  try {
    const result = await authenticate()
    password.value = ''
    if (result.status === 'mfa') {
      step.value = 'mfa'
    } else if (result.status === 'bind') {
      otpauthUri.value = (await platformClient!.startLoginBinding()).otpauthUri
      step.value = 'bind'
    } else {
      await router.replace(safeRedirect(route.query.redirect))
    }
  } catch (cause) {
    showError(cause)
  } finally {
    busy.value = false
  }
}

// 密码登录与验证码登录的结果形态相同，统一处理自动进入、选择租户与无租户；redirect 随之带到选择租户页。
async function enterTenant(authenticate: () => Promise<TenantLoginResult>) {
  busy.value = true
  clearError()
  try {
    const result = await authenticate()
    password.value = ''
    code.value = ''
    if (result.status === 'mfa') {
      step.value = 'mfa'
    } else if (result.status === 'mfaBindRequired') {
      bindMembershipId = result.membershipId
      step.value = 'bind'
    } else if (result.status === 'ipNotAllowed') {
      loginFlow.memberships = result.memberships
      await router.replace('/ip-not-allowed')
    } else if (result.status === 'selectTenant') {
      loginFlow.memberships = result.memberships
      await router.push({ path: '/select-tenant', query: route.query })
    } else if (result.status === 'noTenant') {
      await router.push('/no-tenant')
    } else {
      await router.replace(safeRedirect(route.query.redirect))
    }
  } catch (cause) {
    error.value = errorTip(cause, t)
    // 待 MFA 已过期或登录会话已失效：只能重新输入 First Factor。
    if (step.value !== 'credentials' && isSessionLost(cause)) step.value = 'credentials'
  } finally {
    busy.value = false
  }
}

const login = () =>
  isPlatform
    ? enterPlatform(() => platformClient!.login(account.value, password.value))
    : enterTenant(() => tenantClient!.login(account.value, password.value))

const codeLogin = () => enterTenant(() => tenantClient!.loginWithCode(target.value, code.value))

const submitMfa = (factor: MfaFactor) =>
  isPlatform
    ? enterPlatform(() => platformClient!.submitMfa(factor))
    : enterTenant(() => tenantClient!.submitMfa(factor))

// 恢复码已保存：Platform 端此时才签发 Token，Tenant 端重新走授权码流程进入被拒的 Membership。
const bound = () =>
  isPlatform
    ? enterPlatform(async () => ({
        status: 'signedIn',
        session: await platformClient!.completeLogin(),
      }))
    : enterTenant(async () => ({
        status: 'signedIn',
        session: await tenantClient!.selectTenant(bindMembershipId),
      }))

// 注册后用同一账号密码登录，新身份没有 Membership，因此进入无租户页。
const registered = (newAccount: string, newPassword: string) => {
  account.value = newAccount
  return enterTenant(() => tenantClient!.login(newAccount, newPassword))
}

async function retryLogout() {
  busy.value = true
  await signOut(tenantClient!)
  busy.value = false
}
</script>

<template>
  <AuthCard :title="t('auth.title')">
    <ErrorAlert
      v-if="isPlatform && loginFlow.logoutFailed"
      class="page-error"
      :tip="{ message: t('auth.logoutFailed') }"
    />
    <ErrorAlert v-if="error" class="page-error" :tip="error" />
    <template v-if="!isPlatform && loginFlow.logoutFailed">
      <ErrorAlert class="page-error" :tip="{ message: t('auth.logoutFailed') }" />
      <el-button :loading="busy" @click="retryLogout">{{ t('auth.retryLogout') }}</el-button>
    </template>
    <MfaLoginForm
      v-if="step === 'mfa'"
      :busy="busy"
      @submit="submitMfa"
      @cancel="backToCredentials"
    />
    <section v-else-if="step === 'bind'" :aria-label="t('mfa.bindTitle')">
      <h3>{{ t('mfa.bindTitle') }}</h3>
      <p>{{ t('mfa.bindRequired') }}</p>
      <MfaBindForm
        :otpauth-uri="isPlatform ? otpauthUri : undefined"
        :confirm="isPlatform ? platformClient!.confirmLoginBinding : undefined"
        @bound="bound"
        @submitting="clearError"
        @error="showError"
      />
      <el-button v-if="isPlatform" link @click="backToCredentials">{{
        t('auth.backToLogin')
      }}</el-button>
    </section>
    <template v-else>
      <nav v-if="!isPlatform" class="modes">
        <el-button
          v-for="item in ['password', 'code', 'register'] as const"
          :key="item"
          link
          :type="mode === item ? 'primary' : 'default'"
          :data-testid="`mode-${item}`"
          @click="switchMode(item)"
          >{{ t(`auth.mode.${item}`) }}</el-button
        >
      </nav>
      <RegisterForm
        v-if="!isPlatform && mode === 'register'"
        @registered="registered"
        @submitting="clearError"
        @error="showError"
      />
      <el-form
        v-else-if="!isPlatform && mode === 'code'"
        label-position="top"
        @submit.prevent="codeLogin"
      >
        <el-form-item :label="t('code.target')" for="code-target">
          <el-input
            id="code-target"
            v-model="target"
            name="code-target"
            autocomplete="username"
            required
          />
        </el-form-item>
        <el-form-item :label="t('code.code')" for="code">
          <div class="code-row">
            <el-input
              id="code"
              v-model="code"
              name="code"
              autocomplete="one-time-code"
              inputmode="numeric"
              required
            />
            <SendCodeButton
              :target="target"
              :send="tenantClient!.sendLoginCode"
              @error="showError"
            />
          </div>
        </el-form-item>
        <el-button native-type="submit" type="primary" :loading="busy">{{
          t('auth.login')
        }}</el-button>
      </el-form>
      <el-form v-else label-position="top" @submit.prevent="login">
        <el-form-item :label="t('auth.account')" :for="`${fieldPrefix}-account`">
          <el-input
            :id="`${fieldPrefix}-account`"
            v-model="account"
            name="account"
            autocomplete="username"
            required
          />
        </el-form-item>
        <el-form-item :label="t('auth.password')" :for="`${fieldPrefix}-password`">
          <el-input
            :id="`${fieldPrefix}-password`"
            v-model="password"
            name="password"
            type="password"
            autocomplete="current-password"
            required
            show-password
          />
        </el-form-item>
        <el-button v-if="isPlatform" native-type="submit" type="primary" :loading="busy">{{
          t('auth.login')
        }}</el-button>
        <div v-else class="submit-row">
          <el-button native-type="submit" type="primary" :loading="busy">{{
            t('auth.login')
          }}</el-button>
          <router-link to="/forgot-password" data-testid="forgot-password">{{
            t('auth.forgotPassword')
          }}</router-link>
        </div>
      </el-form>
    </template>
  </AuthCard>
</template>

<style scoped>
.page-error {
  margin-bottom: var(--forge-space-3);
}
h3 {
  margin: 0 0 var(--forge-space-2);
  font-size: var(--forge-font-size-md);
  font-weight: 600;
}
.modes {
  display: flex;
  gap: var(--forge-space-2);
  margin-bottom: var(--forge-space-3);
}
.submit-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
}
.submit-row a {
  color: var(--el-color-primary);
  text-decoration: none;
}
.code-row {
  display: flex;
  gap: var(--forge-space-2);
  width: 100%;
}
</style>
