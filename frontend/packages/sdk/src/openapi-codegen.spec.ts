import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { spawnSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

const sdkRoot = resolve(fileURLToPath(import.meta.url), '../..')
const generatorScript = resolve(sdkRoot, 'scripts/generate-openapi.ts')
const defaultSchema = resolve(sdkRoot, 'openapi/schema.json')

describe('OpenAPI 3.1 TypeScript codegen pipeline', () => {
  it('默认契约与已生成 src/generated/openapi.ts 保持一致（--check 通过）', () => {
    const result = spawnSync(process.execPath, [generatorScript, '--check'], {
      cwd: sdkRoot,
      encoding: 'utf8',
    })
    expect(result.status, result.stderr).toBe(0)
  })

  it('可从 OpenAPI 3.1 规范生成 TypeScript 类型，并在产物漂移时由 --check 检出', async () => {
    const dir = await mkdtemp(join(tmpdir(), 'forge-openapi-'))
    try {
      const output = join(dir, 'client.ts')
      const generate = spawnSync(
        process.execPath,
        [generatorScript, '--input', defaultSchema, '--output', output],
        { cwd: sdkRoot, encoding: 'utf8' },
      )
      expect(generate.status, generate.stderr).toBe(0)

      const content = await readFile(output, 'utf8')
      expect(content).toContain('export interface paths')
      expect(content).toContain('"/platform/v1/tenants"')
      expect(content).toContain('"/platform/v1/tenants/{tenant_id}"')
      expect(content).toContain('has_more: boolean')
      expect(content).toContain('"application/problem+json"')
      expect(content).toContain('"X-Trace-Id"')

      const checkFresh = spawnSync(
        process.execPath,
        [generatorScript, '--input', defaultSchema, '--output', output, '--check'],
        { cwd: sdkRoot, encoding: 'utf8' },
      )
      expect(checkFresh.status, checkFresh.stderr).toBe(0)

      await writeFile(output, `${content}\n// drifted\n`, 'utf8')
      const checkDrifted = spawnSync(
        process.execPath,
        [generatorScript, '--input', defaultSchema, '--output', output, '--check'],
        { cwd: sdkRoot, encoding: 'utf8' },
      )
      expect(checkDrifted.status).toBe(1)
    } finally {
      await rm(dir, { recursive: true, force: true })
    }
  })

  it('支持经 INIT_CWD 解析相对路径、忽略 -- 分隔符并拒绝缺失参数值的选项', async () => {
    const dir = await mkdtemp(join(tmpdir(), 'forge-openapi-cwd-'))
    try {
      const schemaCopy = join(dir, 'custom.json')
      await writeFile(schemaCopy, await readFile(defaultSchema, 'utf8'), 'utf8')

      const generate = spawnSync(
        process.execPath,
        [generatorScript, '--', '--input', './custom.json', '--output', './out/api.ts'],
        {
          cwd: sdkRoot,
          env: { ...process.env, INIT_CWD: dir },
          encoding: 'utf8',
        },
      )
      expect(generate.status, generate.stderr).toBe(0)
      expect(await readFile(join(dir, 'out/api.ts'), 'utf8')).toContain('export interface paths')

      const missingValue = spawnSync(process.execPath, [generatorScript, '--input', '--check'], {
        cwd: sdkRoot,
        encoding: 'utf8',
      })
      expect(missingValue.status).not.toBe(0)
      expect(missingValue.stderr).toContain('Missing value for --input')
    } finally {
      await rm(dir, { recursive: true, force: true })
    }
  })
})
