import { test } from 'node:test'
import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { Context } from '@deepseek-ai/cordis'
import { defineTool, type ToolRunContext } from '@deepseek-ai/dsh-tools'
import { executeTool, installTestTools } from './dsh-host.ts'
import { ToolStep } from '@deepseek-ai/dsh-tools/pipeline'
import { createUserMessage } from '@deepseek-ai/dsh-llm'
import { CoachService } from '../packages/coach/src/service.ts'
import { Config } from '../packages/coach/src/config.ts'
import { makeTools } from '../packages/coach/src/tools.ts'

const material = {
  ok: true,
  source_id: 'BVfixture',
  title: 'Map observation',
  text: 'Check allied positions before crossing the river toward the next objective.',
  evidence_level: 'subtitle_full',
}
const request = {
  action: 'fetch',
  provider_tool: 'bili_subtitle',
  provider_args: { bvid: 'BVfixture' },
  source_id: material.source_id,
  locator: 'paragraph 1',
}
const context = createUserMessage({
  source: { kind: 'dota-coach-memory', form: 'notice' },
  content: [{ type: 'text', text: 'Fixture source context' }],
})
test('video discovery preserves host policy and never imports search results as knowledge', async (t) => {
  const home = await mkdtemp(join(tmpdir(), 'dota-source-search-'))
  const ctx = new Context()
  installTestTools(ctx)
  const service = new CoachService(ctx, Config({ memoryEnabled: false }), home, '.')
  t.after(async () => {
    await service.dispose()
    await rm(home, { recursive: true, force: true })
  })
  let denied = true,
    calls = 0
  ctx.tools.register(
    defineTool({
      name: 'bili_search',
      description: 'Synthetic public video discovery',
      parameters: { query: { type: 'string', required: true } },
      output: {
        schema: { type: 'object', additionalProperties: true },
        render: (_a, value) => [{ type: 'text', text: JSON.stringify(value) }],
      },
      async execute() {
        calls++
        return { items: [{ title: 'Fixture', url: 'https://www.bilibili.com/video/BV1xx411c7mD' }] }
      },
    }),
  )
  for (const tool of makeTools((name, args, exec) => service.invokeTool(name, args, exec)))
    ctx.tools.register(tool)
  ctx.on('tools/pre-execute', async (exec, next) => {
    if (exec.name === 'bili_search') {
      assert.equal(exec.rootCallId, 'search-root')
      assert.equal(typeof exec.parent?.token, 'symbol')
      if (denied) return { kind: 'deny', reason: 'Fixture denial' }
    }
    return next()
  })
  const invoke = () =>
    executeTool(ctx, {
      callId: 'search-root' as ToolRunContext['callId'],
      name: 'dota_source',
      arguments: { action: 'search', provider_tool: 'bili_search', query: 'Dota objectives' },
      signal: new AbortController().signal,
    })
  const blocked = await invoke()
  assert.equal((blocked.value as { reason: string }).reason, 'source_search_failed')
  assert.equal(calls, 0)
  denied = false
  const result = await invoke()
  assert.equal((result.value as { evidence_level: string }).evidence_level, 'discovery_only')
  assert.equal(calls, 1)
  assert.equal(service.store.list('source').length, 0)
  assert.equal(service.store.list('note').length, 0)
  assert.equal(
    (
      await service.invoke('dota_source', {
        action: 'search',
        provider_tool: 'yt_search',
        query: 'Dota',
      })
    ).reason,
    'source_provider_unavailable',
  )
})
test('published source dispatch preserves parent policy and forwards deferred context', async (t) => {
  const home = await mkdtemp(join(tmpdir(), 'dota-source-sdk-'))
  const ctx = new Context()
  installTestTools(ctx)
  const service = new CoachService(ctx, Config({ memoryEnabled: false }), home, '.')
  t.after(async () => {
    await service.dispose()
    await rm(home, { recursive: true, force: true })
  })
  let denied = true,
    calls = 0
  ctx.tools.register(
    defineTool({
      name: 'bili_subtitle',
      description: 'Fixture subtitle provider',
      parameters: { bvid: { type: 'string', required: true } },
      output: {
        schema: { type: 'object', additionalProperties: true },
        render: (_args, value) => [{ type: 'text', text: JSON.stringify(value) }],
      },
      async execute(_args, exec) {
        calls++
        exec.deferContext(context)
        return material
      },
    }),
  )
  for (const tool of makeTools((name, args, exec) => service.invokeTool(name, args, exec)))
    ctx.tools.register(tool)
  ctx.on('tools/pre-execute', async (exec, next) => {
    if (exec.name === 'bili_subtitle') {
      assert.equal(typeof exec.parent?.token, 'symbol')
      assert.equal(exec.rootCallId, 'source-root')
      if (denied) return { kind: 'deny', reason: 'Fixture policy denial' }
    }
    return next()
  })
  const invoke = () =>
    executeTool(ctx, {
      callId: 'source-root' as ToolRunContext['callId'],
      name: 'dota_source',
      arguments: request,
      signal: new AbortController().signal,
    })
  const rejected = await invoke()
  assert.equal((rejected.value as { reason: string }).reason, 'source_fetch_failed')
  assert.equal(calls, 0)
  assert.equal(service.store.list('source').length, 0)
  denied = false
  const saved = await invoke()
  assert.equal((saved.value as { ok: boolean }).ok, true, JSON.stringify(saved.value))
  assert.equal(calls, 1)
  assert.deepEqual(saved.additionalContexts, [context])
  assert.equal(service.store.list('source')[0]!.body, material.text)
})
test('nested source dispatch retains admission, scope, cancellation and result context', async (t) => {
  const home = await mkdtemp(join(tmpdir(), 'dota-source-step-'))
  const ctx = new Context()
  installTestTools(ctx)
  const service = new CoachService(ctx, Config({ memoryEnabled: false }), home, '.')
  t.after(async () => {
    await service.dispose()
    await rm(home, { recursive: true, force: true })
  })
  const controller = new AbortController()
  const signal = controller.signal
  const agent = { id: 'source-agent' } as NonNullable<ToolRunContext['agent']>
  const deferred: unknown[] = []
  let concluded = 0
  let dispatched = 0
  const register = () =>
    ctx.tools.register(
      defineTool({
        name: 'bili_subtitle',
        description: 'Fixture subtitle provider',
        parameters: { bvid: { type: 'string', required: true } },
        output: {
          schema: { type: 'object', additionalProperties: true },
          render: (_args, value) => [{ type: 'text', text: JSON.stringify(value) }],
        },
        async execute(args, exec) {
          dispatched++
          assert.equal(exec.signal.aborted, false)
          assert.equal(exec.toolStep, toolStep)
          assert.equal(exec.agent, agent)
          assert.equal(exec.rootCallId, owner.rootCallId)
          assert.equal(exec.parent?.token, owner.token)
          assert.equal(exec.parent?.host, owner.host)
          assert.equal(exec.name, 'bili_subtitle')
          assert.deepEqual(args, request.provider_args)
          exec.deferContext(context)
          exec.concludeTurn()
          return material
        },
      }),
    )
  const unregister = register()
  const toolStep = ToolStep.capture(ctx.tools, agent)
  const owner = {
    callId: 'source-owner',
    rootCallId: 'root-conversation',
    token: Symbol(),
    name: 'dota_source',
    arguments: request,
    signal,
    toolStep,
    agent,
    deferContext: (value: unknown) => deferred.push(value),
    concludeTurn: () => {
      concluded++
    },
  } as ToolRunContext
  const invoke = () => service.invoke('dota_source', request, signal, owner)
  const saved = await invoke()
  assert.equal(saved.ok, true, JSON.stringify(saved))
  assert.equal(service.store.list('source')[0]!.body, material.text)
  assert.deepEqual(deferred, [context])
  assert.equal(concluded, 1)
  const guard = ctx.tools.guard(() => 'Fixture policy denial')
  assert.equal((await invoke()).reason, 'source_fetch_failed')
  guard()
  unregister()
  assert.equal((await invoke()).reason, 'source_provider_unavailable')
  // A replacement under the same name is not admitted by the captured step.
  register()
  assert.equal((await invoke()).reason, 'source_fetch_failed')
  controller.abort()
  const cancelled = await service.invoke('dota_source', request, signal, {
    ...owner,
    toolStep: ToolStep.capture(ctx.tools, agent),
  })
  assert.equal(cancelled.ok, false)
  assert.equal(dispatched, 1)
  assert.equal(service.store.list('source').length, 1)
  assert.deepEqual(deferred, [context])
  assert.equal(concluded, 1)
})
