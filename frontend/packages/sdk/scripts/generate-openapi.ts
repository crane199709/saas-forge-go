import { mkdir, readFile, writeFile } from 'node:fs/promises'
import { dirname, resolve } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'
import openapiTS, { astToString, COMMENT_HEADER } from 'openapi-typescript'

const packageRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const defaultInput = resolve(packageRoot, 'openapi/schema.json')
const defaultOutput = resolve(packageRoot, 'src/generated/openapi.ts')

interface CliOptions {
  input: string
  output: string
  check: boolean
}

function callerWorkingDir(): string {
  return process.env.INIT_CWD ? resolve(process.env.INIT_CWD) : process.cwd()
}

function readOptionValue(argv: string[], index: number, flag: string): string {
  const next = argv[index + 1]
  if (!next || next.startsWith('-')) {
    throw new Error(`Missing value for ${flag}`)
  }
  return next
}

function resolveUserPath(value: string, cwd: string): string {
  if (/^https?:\/\//i.test(value)) return value
  return resolve(cwd, value)
}

function parseArgs(argv: string[]): CliOptions {
  const cwd = callerWorkingDir()
  let input = process.env.FORGE_OPENAPI_SPEC
    ? resolveUserPath(process.env.FORGE_OPENAPI_SPEC, cwd)
    : defaultInput
  let output = defaultOutput
  let check = false

  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i]!
    if (arg === '--') {
      continue
    } else if (arg === '--check') {
      check = true
    } else if (arg === '--input') {
      input = resolveUserPath(readOptionValue(argv, i, '--input'), cwd)
      i++
    } else if (arg === '--output') {
      output = resolve(cwd, readOptionValue(argv, i, '--output'))
      i++
    } else if (!arg.startsWith('-')) {
      input = resolveUserPath(arg, cwd)
    } else {
      throw new Error(`Unknown argument: ${arg}`)
    }
  }

  return { input, output, check }
}

function toSource(input: string): URL {
  if (/^https?:\/\//i.test(input)) return new URL(input)
  return pathToFileURL(resolve(callerWorkingDir(), input))
}

export async function generateOpenApiTypes(input: string): Promise<string> {
  const ast = await openapiTS(toSource(input))
  return `${COMMENT_HEADER}${astToString(ast).trimEnd()}\n`
}

async function main() {
  const options = parseArgs(process.argv.slice(2))
  const generated = await generateOpenApiTypes(options.input)

  if (options.check) {
    let existing: string
    try {
      existing = await readFile(options.output, 'utf8')
    } catch {
      console.error(`OpenAPI generated file is missing: ${options.output}`)
      process.exitCode = 1
      return
    }
    if (existing !== generated) {
      console.error(
        `OpenAPI generated types are out of date (${options.output}). Run "pnpm generate:openapi".`,
      )
      process.exitCode = 1
      return
    }
    console.log(`OpenAPI generated types are up to date: ${options.output}`)
    return
  }

  await mkdir(dirname(options.output), { recursive: true })
  await writeFile(options.output, generated, 'utf8')
  console.log(`Generated OpenAPI 3.1 types -> ${options.output}`)
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  await main()
}
