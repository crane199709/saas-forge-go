import vue from '@vitejs/plugin-vue'
import { defineConfig } from 'vitest/config'
import { sharedVersions } from '../../federation.shared.ts'

export default defineConfig({
  plugins: [vue()],
  define: { __SHARED_VERSIONS__: JSON.stringify(sharedVersions()) },
  test: {
    environment: 'jsdom',
    setupFiles: ['./src/test-setup.ts'],
  },
})
