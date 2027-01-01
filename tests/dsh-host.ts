import assert from 'node:assert/strict'
import type { Context } from '@deepseek-ai/cordis'
import SystemPrompt from '@deepseek-ai/dsh-system-prompt'
import Tools, { type ToolExecutionInput, type ToolExecutionResult } from '@deepseek-ai/dsh-tools'
import { NativeToolRegistry } from '@deepseek-ai/dsh-tools/pipeline'
import { PtcToolRegistry } from '@deepseek-ai/dsh-tool-registry-ptc'

export function installTestTools(ctx: Context, mode: 'native' | 'ptc' = 'native') {
  new SystemPrompt(ctx, SystemPrompt.Config({}))
  new Tools(ctx)
  if (mode === 'ptc') {
    const root = new PtcToolRegistry(ctx, { name: 'run_code', host: 'bound' })
    root.mountRoot()
    return root
  }
  ctx.tools.setRoot(new NativeToolRegistry())
}

// Exercise the public model-batch API, including correlation and deferred context.
export async function executeTool(
  ctx: Context,
  input: Pick<
    ToolExecutionInput,
    'callId' | 'name' | 'arguments' | 'signal' | 'agent' | 'toolStep'
  >,
): Promise<ToolExecutionResult> {
  const batch = await ctx.tools.execute({
    calls: [
      {
        type: 'tool-call',
        id: input.callId,
        name: input.name,
        arguments: JSON.stringify(input.arguments),
      },
    ],
    signal: input.signal,
    agent: input.agent,
    toolStep: input.toolStep,
  })
  assert.equal(batch.results.length, 1)
  const [call] = batch.results
  assert.ok(call)
  assert.equal(call.callId, input.callId)
  return { ...call.result, additionalContexts: batch.additionalContexts }
}
