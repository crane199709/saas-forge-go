import { describe, expect, it } from 'vitest'
import { ApiError } from '@crane199709/sdk'
import { errorTip } from './error-tip'
import { createPlatformI18n, createTenantI18n } from './i18n'

describe('unified shell i18n and errorTip', () => {
  it('merges common messages with realm-specific overrides without cross-realm leakage', () => {
    const platform = createPlatformI18n().global
    const tenant = createTenantI18n().global

    // 共享基础词条双端一致
    expect(platform.t('app.product')).toBe('SaaS Forge')
    expect(tenant.t('app.product')).toBe('SaaS Forge')
    expect(platform.t('error.unknown')).toBe(tenant.t('error.unknown'))
    expect(platform.t('mfa.bindConfirm')).toBe(tenant.t('mfa.bindConfirm'))

    // 双端同名差异词条严格保持各自原有文案
    expect(platform.t('app.title')).toBe('SaaS Forge 平台控制台')
    expect(tenant.t('app.title')).toBe('SaaS Forge 租户端')
    expect(platform.t('auth.title')).toBe('运营登录')
    expect(tenant.t('auth.title')).toBe('租户登录')
    expect(platform.t('auth.account')).toBe('运营账号')
    expect(tenant.t('auth.account')).toBe('账号或邮箱')
    expect(platform.t('auth.logout')).toBe('退出登录')
    expect(tenant.t('auth.logout')).toBe('退出')
    expect(platform.t('audit.title')).toBe('平台审计')
    expect(tenant.t('audit.title')).toBe('审计日志')
    expect(platform.t('account.mfa.title')).toBe('验证器')
    expect(tenant.t('account.mfa.title')).toBe('两步验证')
    expect(platform.t('result.home')).toBe('返回首页')
    expect(tenant.t('result.workbench')).toBe('返回工作台')
  })

  it('never emits raw errorCode keys when userTip is absent in either realm', () => {
    const platform = createPlatformI18n().global
    const tenant = createTenantI18n().global
    const codes = [
      'task.alreadyRunning',
      'task.tenantNotEligible',
      'auth.mfaExpired',
      'auth.mfaRequired',
      'mfa.notBound',
      'mfa.codeInvalid',
      'mfa.recoveryCodeInvalid',
      'mfa.bindingExpired',
      'password.tooShort',
      'password.tooLong',
      'password.tooCommon',
      'password.sameAsIdentifier',
      'password.currentInvalid',
      'password.resetExpired',
      'password.mfaRequired',
    ]
    for (const code of codes) {
      const error = new ApiError({ code, httpStatus: 400 })
      for (const locale of [platform, tenant]) {
        const tip = errorTip(error, locale.t)
        expect(tip.message).not.toContain('errorCode.')
        expect(tip.message.length).toBeGreaterThan(0)
      }
    }
  })
})
