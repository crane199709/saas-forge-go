/** 技术验证阶段的 SDK 模块身份，用引用相等性发现重复加载。 */
export const sdkRuntime = Object.freeze({ version: '0.3.0-SNAPSHOT' })

export {
  accessControlKey,
  createAccessControl,
  subAppContainerName,
  useAccessControl,
} from './access'
export type {
  AccessControl,
  MenuNode,
  NavigationLayout,
  NavigationLayoutNode,
  SubAppEntry,
  TenantAccess,
} from './access'
export { ApiError } from './api'
export type {
  ApiErrorInit,
  ApiResponse,
  FieldError,
  Page,
  PageMeta,
  ProblemDetails,
  ProblemFieldError,
  RestPage,
  RestPageMeta,
} from './api'
export {
  createApiClient,
  createForgeApiClient,
  parseProblemDetails,
  readTraceId,
  toProblemApiError,
} from './rest'
export type { ApiCallResult, ApiClient, ApiClientOptions } from './rest'
export type {
  components as ForgeApiComponents,
  operations as ForgeApiOperations,
  paths as ForgeApiPaths,
} from './generated/openapi'
export {
  createPlatformClient,
  createTenantClient,
  platformClientKey,
  platformRealm,
  tenantClientKey,
  tenantRealm,
  useTenantClient,
} from './auth'
export type {
  CodeDelivery,
  InvitationAcceptance,
  InvitationPreview,
  MfaFactor,
  PasswordReset,
  PasswordResetTicket,
  PlatformClient,
  PlatformLoginResult,
  PlatformSession,
  PlatformSessionListener,
  RealmConfig,
  RealmSession,
  RecoveryCodes,
  RegistrationInput,
  SessionChange,
  TenantClient,
  TenantLoginResult,
  TenantIpDenial,
  TenantMembership,
  TenantSession,
  TenantSessionListener,
} from './auth'
